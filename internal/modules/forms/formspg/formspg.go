// Package formspg implements formsvc.Store on PostgreSQL, over the tables of
// migrations 15001 and 15002.
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Each write
// saves its audit events to audit_outbox in the same transaction. Nothing is
// deleted; the migration's guards refuse any change to a final record.
package formspg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/tenancy"
)

// Store is a formsvc.Store backed by PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ formsvc.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

func checkIDs(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return forms.ErrInvalid
		}
	}
	return nil
}

func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) tx(ctx context.Context, tenantID string, events []audit.Event, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		for _, e := range events {
			if e.TenantID != tenantID {
				return forms.ErrInvalid
			}
			if err := pgstore.EnqueueTx(ctx, tx, e, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

// one reports a write that touched no row as not found or conflict: found
// says whether the row exists at all.
func one(ctx context.Context, tx pgx.Tx, tenantID, table, id string, affected int64) error {
	if affected == 1 {
		return nil
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE tenant_id = $1 AND id = $2)`, tenantID, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return forms.ErrNotFound
	}
	return forms.ErrConflict
}

// ---- Templates ----

const templateCols = `id::text, tenant_id::text, name, status, draft, COALESCE(draft_by::text, ''), draft_at,
	created_by::text, created_at, synthetic`

func scanTemplate(row pgx.Row) (forms.Template, error) {
	var t forms.Template
	var draft []byte
	if err := row.Scan(&t.ID, &t.TenantID, &t.Name, &t.Status, &draft, &t.DraftBy, &t.DraftAt,
		&t.CreatedBy, &t.CreatedAt, &t.Synthetic); err != nil {
		return forms.Template{}, err
	}
	if draft != nil {
		d, err := forms.ParseDefinition(draft)
		if err != nil {
			return forms.Template{}, err
		}
		t.Draft = &d
	}
	return t, nil
}

// CreateTemplate implements formsvc.Store.
func (s *Store) CreateTemplate(ctx context.Context, t forms.Template, events []audit.Event) error {
	if err := checkIDs(t.ID, t.CreatedBy); err != nil {
		return err
	}
	return s.tx(ctx, t.TenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO forms_templates (id, tenant_id, name, status, created_by, created_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, t.ID, t.TenantID, t.Name, t.Status, t.CreatedBy, t.CreatedAt, t.Synthetic)
		return err
	})
}

// Templates implements formsvc.Store.
func (s *Store) Templates(ctx context.Context, tenantID string) ([]forms.Template, error) {
	var out []forms.Template
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+templateCols+` FROM forms_templates WHERE tenant_id = $1 ORDER BY name, id`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTemplate(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// Template implements formsvc.Store.
func (s *Store) Template(ctx context.Context, tenantID, id string) (forms.Template, error) {
	if err := checkIDs(id); err != nil {
		return forms.Template{}, forms.ErrNotFound
	}
	var t forms.Template
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		t, err = scanTemplate(tx.QueryRow(ctx, `SELECT `+templateCols+` FROM forms_templates WHERE tenant_id = $1 AND id = $2`, tenantID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return forms.ErrNotFound
		}
		return err
	})
	return t, err
}

// SaveDraft implements formsvc.Store.
func (s *Store) SaveDraft(ctx context.Context, tenantID, id string, d forms.Definition, by string, at time.Time, events []audit.Event) error {
	if err := checkIDs(id, by); err != nil {
		return err
	}
	b, err := d.Canonical()
	if err != nil {
		return err
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_templates SET draft = $3, draft_by = $4, draft_at = $5
			WHERE tenant_id = $1 AND id = $2 AND status = 'active'`, tenantID, id, b, by, at)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_templates", id, tag.RowsAffected())
	})
}

// Publish implements formsvc.Store.
func (s *Store) Publish(ctx context.Context, v forms.Version, events []audit.Event) (forms.Version, error) {
	if err := checkIDs(v.ID, v.TemplateID, v.PublishedBy); err != nil {
		return forms.Version{}, err
	}
	b, err := v.Definition.Canonical()
	if err != nil {
		return forms.Version{}, err
	}
	err = s.tx(ctx, v.TenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		// Lock the template row, so two publishes take turns.
		var draft []byte
		var name, status string
		var synthetic bool
		err := tx.QueryRow(ctx, `SELECT name, status, draft, synthetic FROM forms_templates
			WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, v.TenantID, v.TemplateID).Scan(&name, &status, &draft, &synthetic)
		if errors.Is(err, pgx.ErrNoRows) {
			return forms.ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != forms.TemplateActive || draft == nil {
			return forms.ErrConflict
		}
		stored, err := forms.ParseDefinition(draft)
		if err != nil {
			return err
		}
		sb, err := stored.Canonical()
		if err != nil {
			return err
		}
		if string(sb) != string(b) {
			// The draft changed after the caller read it.
			return forms.ErrConflict
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) + 1 FROM forms_versions
			WHERE tenant_id = $1 AND template_id = $2`, v.TenantID, v.TemplateID).Scan(&v.Version); err != nil {
			return err
		}
		v.TemplateName = name
		if _, err := tx.Exec(ctx, `INSERT INTO forms_versions (id, tenant_id, template_id, version, definition,
			definition_sha256, published_by, published_at, synthetic) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			v.ID, v.TenantID, v.TemplateID, v.Version, b, v.DefinitionSHA256, v.PublishedBy, v.PublishedAt, synthetic); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE forms_templates SET draft = NULL, draft_by = NULL, draft_at = NULL
			WHERE tenant_id = $1 AND id = $2`, v.TenantID, v.TemplateID)
		return err
	})
	if err != nil {
		return forms.Version{}, err
	}
	return v, nil
}

// Retire implements formsvc.Store.
func (s *Store) Retire(ctx context.Context, tenantID, id string, events []audit.Event) error {
	if err := checkIDs(id); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_templates SET status = 'retired' WHERE tenant_id = $1 AND id = $2 AND status = 'active'`,
			tenantID, id)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_templates", id, tag.RowsAffected())
	})
}

const versionCols = `v.id::text, v.tenant_id::text, v.template_id::text, t.name, v.version, v.definition,
	v.definition_sha256, v.published_by::text, v.published_at`

const versionFrom = ` FROM forms_versions v JOIN forms_templates t ON t.tenant_id = v.tenant_id AND t.id = v.template_id `

func scanVersion(row pgx.Row) (forms.Version, error) {
	var v forms.Version
	var def []byte
	if err := row.Scan(&v.ID, &v.TenantID, &v.TemplateID, &v.TemplateName, &v.Version, &def,
		&v.DefinitionSHA256, &v.PublishedBy, &v.PublishedAt); err != nil {
		return forms.Version{}, err
	}
	d, err := forms.ParseDefinition(def)
	if err != nil {
		return forms.Version{}, err
	}
	v.Definition = d
	return v, nil
}

// Versions implements formsvc.Store.
func (s *Store) Versions(ctx context.Context, tenantID, templateID string) ([]forms.Version, error) {
	if err := checkIDs(templateID); err != nil {
		return nil, forms.ErrNotFound
	}
	var out []forms.Version
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+versionCols+versionFrom+`WHERE v.tenant_id = $1 AND v.template_id = $2 ORDER BY v.version`,
			tenantID, templateID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v, err := scanVersion(rows)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

// Version implements formsvc.Store.
func (s *Store) Version(ctx context.Context, tenantID, id string) (forms.Version, error) {
	if err := checkIDs(id); err != nil {
		return forms.Version{}, forms.ErrNotFound
	}
	var v forms.Version
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = scanVersion(tx.QueryRow(ctx, `SELECT `+versionCols+versionFrom+`WHERE v.tenant_id = $1 AND v.id = $2`, tenantID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return forms.ErrNotFound
		}
		return err
	})
	return v, err
}

// ---- Responses ----

const responseCols = `r.id::text, r.tenant_id::text, r.template_id::text, t.name, r.version_id::text, v.version,
	r.owner_type, r.owner_id, r.class, r.status, COALESCE(r.amends::text, ''),
	COALESCE((SELECT a.id::text FROM forms_responses a WHERE a.tenant_id = r.tenant_id AND a.amends = r.id
		AND a.status <> 'voided' ORDER BY a.created_at DESC, a.id DESC LIMIT 1), ''),
	r.created_by::text, r.created_at, r.submitted_at, r.signed_at, COALESCE(r.voided_by::text, ''), r.voided_at,
	COALESCE(r.void_reason, ''), r.synthetic`

const responseFrom = ` FROM forms_responses r
	JOIN forms_versions v ON v.tenant_id = r.tenant_id AND v.id = r.version_id
	JOIN forms_templates t ON t.tenant_id = r.tenant_id AND t.id = r.template_id `

func scanResponse(row pgx.Row, extra ...any) (forms.Response, error) {
	var r forms.Response
	var class int16
	dst := []any{&r.ID, &r.TenantID, &r.TemplateID, &r.TemplateName, &r.VersionID, &r.Version,
		&r.OwnerType, &r.OwnerID, &class, &r.Status, &r.Amends, &r.AmendedBy,
		&r.CreatedBy, &r.CreatedAt, &r.SubmittedAt, &r.SignedAt, &r.VoidedBy, &r.VoidedAt, &r.VoidReason, &r.Synthetic}
	if err := row.Scan(append(dst, extra...)...); err != nil {
		return forms.Response{}, err
	}
	r.Class = phiguard.Class(class)
	return r, nil
}

// CreateResponse implements formsvc.Store.
func (s *Store) CreateResponse(ctx context.Context, r forms.Response, events []audit.Event) error {
	if err := checkIDs(r.ID, r.TemplateID, r.VersionID, r.CreatedBy); err != nil {
		return err
	}
	if r.Amends != "" {
		if err := checkIDs(r.Amends); err != nil {
			return err
		}
	}
	return s.tx(ctx, r.TenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO forms_responses (id, tenant_id, template_id, version_id, owner_type, owner_id,
			class, status, amends, created_by, created_at, synthetic)
			SELECT $1, $2, $3, v.id, $5, $6, $7, 'draft', $8, $9, $10, $11 FROM forms_versions v
			WHERE v.tenant_id = $2 AND v.id = $4 AND v.template_id = $3`,
			r.ID, r.TenantID, r.TemplateID, r.VersionID, r.OwnerType, r.OwnerID, int16(r.Class), nullUUID(r.Amends),
			r.CreatedBy, r.CreatedAt, r.Synthetic)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return forms.ErrNotFound
		}
		return nil
	})
}

// Response implements formsvc.Store.
func (s *Store) Response(ctx context.Context, tenantID, id string) (forms.Response, []byte, error) {
	if err := checkIDs(id); err != nil {
		return forms.Response{}, nil, forms.ErrNotFound
	}
	var r forms.Response
	var sealed []byte
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanResponse(tx.QueryRow(ctx, `SELECT `+responseCols+`, r.answers_sealed`+responseFrom+
			`WHERE r.tenant_id = $1 AND r.id = $2`, tenantID, id), &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return forms.ErrNotFound
		}
		return err
	})
	return r, sealed, err
}

// Responses implements formsvc.Store.
func (s *Store) Responses(ctx context.Context, tenantID, ownerType, ownerID string) ([]forms.Response, error) {
	if !forms.ValidOwner(ownerType, ownerID) {
		return nil, forms.ErrInvalid
	}
	var out []forms.Response
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+responseCols+responseFrom+
			`WHERE r.tenant_id = $1 AND r.owner_type = $2 AND r.owner_id = $3 ORDER BY r.created_at DESC, r.id DESC`,
			tenantID, ownerType, ownerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanResponse(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// SaveAnswers implements formsvc.Store.
func (s *Store) SaveAnswers(ctx context.Context, tenantID, id string, sealed []byte, events []audit.Event) error {
	if err := checkIDs(id); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_responses SET answers_sealed = $3 WHERE tenant_id = $1 AND id = $2 AND status = 'draft'`,
			tenantID, id, sealed)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_responses", id, tag.RowsAffected())
	})
}

// Submit implements formsvc.Store.
func (s *Store) Submit(ctx context.Context, tenantID, id string, sealed []byte, at time.Time, events []audit.Event) error {
	if err := checkIDs(id); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_responses SET answers_sealed = $3, status = 'submitted', submitted_at = $4
			WHERE tenant_id = $1 AND id = $2 AND status = 'draft'`, tenantID, id, sealed, at)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_responses", id, tag.RowsAffected())
	})
}

// Sign implements formsvc.Store.
func (s *Store) Sign(ctx context.Context, sig forms.Signature, markSealed []byte, events []audit.Event) error {
	if err := checkIDs(sig.ID, sig.ResponseID, sig.SignerUserID); err != nil {
		return err
	}
	return s.tx(ctx, sig.TenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_responses SET status = 'signed', signed_at = $3
			WHERE tenant_id = $1 AND id = $2 AND status = 'submitted'`, sig.TenantID, sig.ResponseID, sig.SignedAt)
		if err != nil {
			return err
		}
		if err := one(ctx, tx, sig.TenantID, "forms_responses", sig.ResponseID, tag.RowsAffected()); err != nil {
			return err
		}
		return insertSignature(ctx, tx, sig, markSealed)
	})
}

// insertSignature writes the signature row. The migration's checks hold a
// staff signature to a staff user and a portal one to its link.
func insertSignature(ctx context.Context, tx pgx.Tx, sig forms.Signature, markSealed []byte) error {
	_, err := tx.Exec(ctx, `INSERT INTO forms_signatures (id, tenant_id, response_id, kind, signer_kind, signer_user_id,
		portal_link_id, identity_check, consent_given, consent_text, mark_sealed, document_sha256, signed_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true, $9, $10, $11, $12, $13)`,
		sig.ID, sig.TenantID, sig.ResponseID, sig.Kind, sig.SignerKind, nullUUID(sig.SignerUserID), nullUUID(sig.PortalLinkID),
		sig.IdentityCheck, sig.ConsentText, markSealed, sig.DocumentSHA256, sig.SignedAt, sig.Synthetic)
	return err
}

// SignInTx implements formsvc.Store. It runs on the portal's transaction:
// it checks the transaction's tenant is the signature's, writes only this
// module's tables and the audit outbox, and never commits or rolls back.
func (s *Store) SignInTx(ctx context.Context, tx pgx.Tx, in formsvc.LinkSign) error {
	sig := in.Signature
	if tx == nil || sig.SignerUserID != "" {
		return forms.ErrInvalid
	}
	if err := checkIDs(sig.TenantID, sig.ID, sig.ResponseID, sig.PortalLinkID); err != nil {
		return err
	}
	var tenant string
	if err := tx.QueryRow(ctx, `SELECT current_setting('app.tenant_id', true)`).Scan(&tenant); err != nil {
		return err
	}
	if tenant != sig.TenantID {
		return forms.ErrInvalid
	}
	if in.AnswersSealed != nil {
		tag, err := tx.Exec(ctx, `UPDATE forms_responses SET answers_sealed = $3, status = 'submitted', submitted_at = $4
			WHERE tenant_id = $1 AND id = $2 AND status = 'draft'`, sig.TenantID, sig.ResponseID, in.AnswersSealed, in.SubmittedAt)
		if err != nil {
			return err
		}
		if err := one(ctx, tx, sig.TenantID, "forms_responses", sig.ResponseID, tag.RowsAffected()); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE forms_responses SET status = 'signed', signed_at = $3
		WHERE tenant_id = $1 AND id = $2 AND status = 'submitted'`, sig.TenantID, sig.ResponseID, sig.SignedAt)
	if err != nil {
		return err
	}
	if err := one(ctx, tx, sig.TenantID, "forms_responses", sig.ResponseID, tag.RowsAffected()); err != nil {
		return err
	}
	if err := insertSignature(ctx, tx, sig, in.MarkSealed); err != nil {
		return err
	}
	for _, e := range in.Events {
		if e.TenantID != sig.TenantID {
			return forms.ErrInvalid
		}
		if err := pgstore.EnqueueTx(ctx, tx, e, ""); err != nil {
			return err
		}
	}
	return nil
}

// Signature implements formsvc.Store.
func (s *Store) Signature(ctx context.Context, tenantID, responseID string) (forms.Signature, []byte, error) {
	if err := checkIDs(responseID); err != nil {
		return forms.Signature{}, nil, forms.ErrNotFound
	}
	var sig forms.Signature
	var mark []byte
	err := s.tx(ctx, tenantID, nil, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, response_id::text, kind, signer_kind,
			COALESCE(signer_user_id::text, ''), COALESCE(portal_link_id::text, ''),
			identity_check, consent_text, mark_sealed, document_sha256, COALESCE(pdf_document_id, ''), COALESCE(pdf_sha256, ''),
			signed_at, synthetic FROM forms_signatures WHERE tenant_id = $1 AND response_id = $2`, tenantID, responseID).Scan(
			&sig.ID, &sig.TenantID, &sig.ResponseID, &sig.Kind, &sig.SignerKind, &sig.SignerUserID, &sig.PortalLinkID, &sig.IdentityCheck,
			&sig.ConsentText, &mark, &sig.DocumentSHA256, &sig.PDFDocumentID, &sig.PDFSHA256, &sig.SignedAt, &sig.Synthetic)
		if errors.Is(err, pgx.ErrNoRows) {
			return forms.ErrNotFound
		}
		return err
	})
	return sig, mark, err
}

// SetPDF implements formsvc.Store.
func (s *Store) SetPDF(ctx context.Context, tenantID, signatureID, documentID, sha256 string, events []audit.Event) error {
	if err := checkIDs(signatureID); err != nil {
		return err
	}
	if !forms.ValidOwnerID(documentID) {
		return forms.ErrInvalid
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_signatures SET pdf_document_id = $3, pdf_sha256 = $4
			WHERE tenant_id = $1 AND id = $2 AND pdf_document_id IS NULL`, tenantID, signatureID, documentID, sha256)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_signatures", signatureID, tag.RowsAffected())
	})
}

// Void implements formsvc.Store.
func (s *Store) Void(ctx context.Context, tenantID, id, by, reason string, at time.Time, events []audit.Event) error {
	if err := checkIDs(id, by); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, events, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE forms_responses SET status = 'voided', voided_by = $3, voided_at = $4, void_reason = $5
			WHERE tenant_id = $1 AND id = $2 AND status <> 'voided'`, tenantID, id, by, at, reason)
		if err != nil {
			return err
		}
		return one(ctx, tx, tenantID, "forms_responses", id, tag.RowsAffected())
	})
}
