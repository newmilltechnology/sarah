// Package docpg implements documents.Store on PostgreSQL over the
// documents module's table (migration 11001).
//
// Every operation runs inside tenancy.WithTenant, so row level security
// scopes the transaction to the tenant, and every value is bound as a
// parameter. Ids that are not canonical uuids are refused before the
// database. Database errors come back as a fixed message with at most the
// SQLSTATE code, never the server's detail text. Nothing here deletes a row.
package docpg

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/tenancy"
)

// Errors New and the store return before the database.
var (
	ErrMissingPool = errors.New("docpg: missing pool")
	ErrInvalid     = errors.New("docpg: invalid value")
)

// Store is a documents.Store backed by PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ documents.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// dbErr is a fixed operation message plus the SQLSTATE code when there was
// one. It holds no original error, so server detail can never ride along.
type dbErr struct{ operation, code string }

func (e dbErr) Error() string {
	if e.code == "" {
		return "docpg: " + e.operation
	}
	return fmt.Sprintf("docpg: %s (SQLSTATE %s)", e.operation, e.code)
}

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
)

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func final(operation string, err error) error {
	if err == nil {
		return nil
	}
	for _, keep := range []error{tenancy.ErrInvalidTenantID, ErrInvalid, documents.ErrNotFound, documents.ErrDuplicate, documents.ErrConflict} {
		if errors.Is(err, keep) {
			return err
		}
	}
	if _, ok := documents.IsFieldError(err); ok {
		return err
	}
	switch sqlState(err) {
	case uniqueViolation:
		return documents.ErrDuplicate
	case foreignKeyViolation:
		return documents.ErrNotFound
	}
	return dbErr{operation: operation, code: sqlState(err)}
}

func (s *Store) tx(ctx context.Context, tenantID, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalid
	}
	return final(operation, tenancy.WithTenant(ctx, s.pool, tenantID, fn))
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const columns = `id::text, tenant_id::text, owner_type, owner_id, title, content_type, size_bytes, sha256,
	COALESCE(upload_id::text, ''), created_by::text, created_at, COALESCE(erased_by::text, ''), COALESCE(erased_by_job, ''), erased_at, file_erased_at, synthetic`

type scanner interface{ Scan(dest ...any) error }

func scan(r scanner) (documents.Document, error) {
	var d documents.Document
	if err := r.Scan(&d.ID, &d.TenantID, &d.OwnerType, &d.OwnerID, &d.Title, &d.ContentType, &d.Size, &d.SHA256,
		&d.UploadID, &d.CreatedBy, &d.CreatedAt, &d.ErasedBy, &d.ErasedByJob, &d.ErasedAt, &d.FileErasedAt, &d.Synthetic); err != nil {
		return documents.Document{}, err
	}
	d.CreatedAt = d.CreatedAt.UTC()
	for _, p := range []**time.Time{&d.ErasedAt, &d.FileErasedAt} {
		if *p != nil {
			t := (*p).UTC()
			*p = &t
		}
	}
	return d, nil
}

// Insert implements documents.Store.
func (s *Store) Insert(ctx context.Context, d documents.Document) error {
	if err := d.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, d.TenantID, "insert document", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO documents (id, tenant_id, owner_type, owner_id, title, content_type, size_bytes,
			sha256, upload_id, created_by, created_at, synthetic)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::uuid, $10::uuid, $11, $12)`,
			d.ID, d.TenantID, d.OwnerType, d.OwnerID, d.Title, d.ContentType, d.Size, d.SHA256, nullable(d.UploadID),
			d.CreatedBy, d.CreatedAt.UTC(), d.Synthetic)
		return err
	})
}

// Get implements documents.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (documents.Document, error) {
	if !ids.IsUUID(id) {
		return documents.Document{}, documents.ErrNotFound
	}
	var d documents.Document
	err := s.tx(ctx, tenantID, "get document", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d, err = scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM documents WHERE id = $1::uuid`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return documents.ErrNotFound
		}
		return err
	})
	return d, err
}

// List implements documents.Store.
func (s *Store) List(ctx context.Context, tenantID, ownerType, ownerID string) ([]documents.Document, error) {
	if !documents.ValidOwnerType(ownerType) || !documents.ValidOwnerID(ownerID) {
		return nil, ErrInvalid
	}
	var out []documents.Document
	err := s.tx(ctx, tenantID, "list documents", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM documents WHERE owner_type = $1 AND owner_id = $2
			ORDER BY created_at DESC, id DESC`, ownerType, ownerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Attach implements documents.Store.
func (s *Store) Attach(ctx context.Context, tenantID, id, uploadID string) error {
	if !ids.IsUUID(id) || !ids.IsUUID(uploadID) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "attach document", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE documents SET upload_id = $2::uuid
			WHERE id = $1::uuid AND upload_id IS NULL AND erased_at IS NULL`, id, uploadID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1::uuid)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return documents.ErrNotFound
		}
		return documents.ErrConflict
	})
}

// Erase implements documents.Store.
func (s *Store) Erase(ctx context.Context, tenantID, id, by string, at time.Time) error {
	if !ids.IsUUID(id) || !ids.IsUUID(by) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "erase document", func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET title = $3, erased_by = $2::uuid, erased_at = $4
			WHERE id = $1::uuid AND erased_at IS NULL`, id, by, documents.ErasedTitle, at.UTC()); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1::uuid)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return documents.ErrNotFound
		}
		return nil
	})
}

// EraseByJob implements documents.Store.
func (s *Store) EraseByJob(ctx context.Context, tenantID, id, job string, at time.Time) (bool, error) {
	if !ids.IsUUID(id) || !jobRE.MatchString(job) {
		return false, ErrInvalid
	}
	var erased bool
	err := s.tx(ctx, tenantID, "erase document by job", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE documents SET title = $3, erased_by_job = $2, erased_at = $4
			WHERE id = $1::uuid AND erased_at IS NULL`, id, job, documents.ErasedTitle, at.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			erased = true
			return nil
		}
		return exists(ctx, tx, id)
	})
	return erased, err
}

// MarkFileErased implements documents.Store.
func (s *Store) MarkFileErased(ctx context.Context, tenantID, id string, at time.Time) error {
	if !ids.IsUUID(id) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "mark file erased", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE documents SET file_erased_at = $2
			WHERE id = $1::uuid AND erased_at IS NOT NULL AND upload_id IS NOT NULL AND file_erased_at IS NULL`, id, at.UTC())
		if err != nil || tag.RowsAffected() == 1 {
			return err
		}
		var erasedWithFile, marked bool
		err = tx.QueryRow(ctx, `SELECT erased_at IS NOT NULL AND upload_id IS NOT NULL, file_erased_at IS NOT NULL
			FROM documents WHERE id = $1::uuid`, id).Scan(&erasedWithFile, &marked)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return documents.ErrNotFound
		case err != nil:
			return err
		case !erasedWithFile:
			return documents.ErrConflict
		}
		return nil // marked already
	})
}

// exists is nil when the row is there, documents.ErrNotFound when not.
func exists(ctx context.Context, tx pgx.Tx, id string) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1::uuid)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return documents.ErrNotFound
	}
	return nil
}

var jobRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
