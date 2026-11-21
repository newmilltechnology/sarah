package proppg

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// DocumentAAD binds a document's sealed bytes to its tenant and row:
// "property_documents.content_enc:" + tenantID + ":" + documentID.
func DocumentAAD(tenantID, documentID string) []byte {
	return []byte("property_documents.content_enc:" + tenantID + ":" + documentID)
}

// errDocumentIntegrity is returned when stored bytes open but do not match
// the stored SHA-256. It carries no content.
var errDocumentIntegrity = dbErr{operation: "document integrity"}

const documentCols = `id::text, tenant_id::text, owner_type, owner_id::text, title, kind, content_type, size_bytes, sha256,
	synthetic, created_at, erased_at, by_upload, COALESCE(upload_id::text, ''), COALESCE(created_by::text, '')`

func scanDocument(row scanner, extra ...any) (property.Document, error) {
	var d property.Document
	var owner, kind string
	dest := append([]any{&d.ID, &d.TenantID, &owner, &d.OwnerID, &d.Title, &kind, &d.ContentType, &d.Size, &d.SHA256,
		&d.Synthetic, &d.CreatedAt, &d.ErasedAt, &d.ByUpload, &d.UploadID, &d.CreatedBy}, extra...)
	if err := row.Scan(dest...); err != nil {
		return property.Document{}, err
	}
	d.OwnerType, d.Kind, d.CreatedAt = property.OwnerType(owner), property.DocKind(kind), d.CreatedAt.UTC()
	if d.ErasedAt != nil {
		at := d.ErasedAt.UTC()
		d.ErasedAt = &at
	}
	return d, nil
}

// matches reports whether content has the document's size and SHA-256.
func matches(d property.Document, content []byte) bool {
	sum := sha256.Sum256(content)
	return int64(len(content)) == d.Size &&
		subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(d.SHA256)) == 1
}

// InsertDocument implements propsvc.Store. The content must match the
// document's size and SHA-256; it is sealed before it is written.
func (s *Store) InsertDocument(ctx context.Context, d property.Document, content []byte, by string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	if d.ByUpload {
		if content != nil || d.UploadID != "" {
			return ErrInvalid
		}
		return s.tx(ctx, d.TenantID, "insert document", func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO property_documents
				(id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, by_upload, created_by, synthetic, created_at)
				VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, $7, $8, $9, true, $10::uuid, $11, $12)`,
				d.ID, d.TenantID, string(d.OwnerType), d.OwnerID, d.Title, string(d.Kind), d.ContentType, d.Size, d.SHA256,
				nullable(by), d.Synthetic, d.CreatedAt.UTC())
			return classify(err)
		})
	}
	if !matches(d, content) {
		return ErrInvalid
	}
	sealed, err := fieldcrypt.Seal(s.fieldKey, content, DocumentAAD(d.TenantID, d.ID))
	if err != nil {
		return dbErr{operation: "seal document"}
	}
	return s.tx(ctx, d.TenantID, "insert document", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_documents
			(id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, content_enc, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11::uuid, $12, $13)`,
			d.ID, d.TenantID, string(d.OwnerType), d.OwnerID, d.Title, string(d.Kind), d.ContentType, d.Size, d.SHA256,
			sealed, nullable(by), d.Synthetic, d.CreatedAt.UTC())
		return classify(err)
	})
}

// GetDocument implements propsvc.Store. The bytes are opened with the field
// key and checked against the stored size and SHA-256.
func (s *Store) GetDocument(ctx context.Context, tenantID, id string) (property.Document, []byte, error) {
	if !uuidsOK(id) {
		return property.Document{}, nil, ErrInvalid
	}
	var d property.Document
	var sealed []byte
	err := s.tx(ctx, tenantID, "get document", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d, err = scanDocument(tx.QueryRow(ctx, `SELECT `+documentCols+`, content_enc FROM property_documents
			WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID), &sealed)
		return one(err)
	})
	if err != nil {
		return property.Document{}, nil, err
	}
	if d.ErasedAt != nil || d.ByUpload {
		return d, nil, nil // the bytes are gone, or kept by the core's upload path
	}
	content, err := fieldcrypt.Open(s.fieldKey, sealed, DocumentAAD(d.TenantID, d.ID))
	if err != nil || !matches(d, content) {
		return property.Document{}, nil, errDocumentIntegrity
	}
	return d, content, nil
}

// AttachDocument implements propsvc.Store: only a pending document takes
// its upload's id, once.
func (s *Store) AttachDocument(ctx context.Context, tenantID, id, uploadID string) error {
	if !uuidsOK(id, uploadID) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "attach document", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_documents SET upload_id = $3::uuid
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND by_upload AND upload_id IS NULL AND erased_at IS NULL`,
			id, tenantID, uploadID)
		if err != nil {
			return classify(err)
		}
		if tag.RowsAffected() == 0 {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM property_documents WHERE id = $1::uuid AND tenant_id = $2::uuid`,
				id, tenantID).Scan(&n); err != nil {
				return classify(err)
			}
			if n == 0 {
				return propsvc.ErrNotFound
			}
			return propsvc.ErrConflict
		}
		return nil
	})
}

// ListDocuments implements propsvc.Store, newest first, without content.
func (s *Store) ListDocuments(ctx context.Context, tenantID string, owner property.OwnerType, ownerID string) ([]property.Document, error) {
	if !uuidsOK(ownerID) {
		return nil, ErrInvalid
	}
	var out []property.Document
	err := s.tx(ctx, tenantID, "list documents", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+documentCols+` FROM property_documents
			WHERE tenant_id = $1::uuid AND owner_type = $2 AND owner_id = $3::uuid
			ORDER BY created_at DESC, id DESC`, tenantID, string(owner), ownerID)
		if err != nil {
			return err
		}
		out, err = collect(rows, func(r scanner) (property.Document, error) { return scanDocument(r) })
		return err
	})
	return out, err
}
