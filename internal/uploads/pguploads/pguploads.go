// Package pguploads implements uploads.Store on PostgreSQL, over the uploads
// table (core migration 0017), inside tenancy.WithTenant. Values pass only
// as bind parameters; no row is ever deleted.
package pguploads

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/uploads"
)

// Store is an uploads.Store backed by the uploads table.
type Store struct{ pool tenancy.Pool }

var _ uploads.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

func (s *Store) in(ctx context.Context, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return uploads.ErrNotFound
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, fn)
}

// Create implements uploads.Store.
func (s *Store) Create(ctx context.Context, r uploads.Record) error {
	return s.in(ctx, r.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO uploads
			(id, tenant_id, module, kind, ref, content_type, size, sha256, status, next_chunk, created_by, created_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			r.ID, r.TenantID, r.Module, r.Kind, r.Ref, r.ContentType, r.Size, r.SHA256, r.Status, r.NextChunk,
			createdBy(r.CreatedBy), r.CreatedAt.UTC(), r.Synthetic)
		return err
	})
}

// Get implements uploads.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (uploads.Record, error) {
	if !ids.IsUUID(id) {
		return uploads.Record{}, uploads.ErrNotFound
	}
	var r uploads.Record
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, module, kind, ref, content_type, size, sha256,
				status, next_chunk, COALESCE(created_by::text, ''), created_at, synthetic
			FROM uploads WHERE tenant_id = $1 AND id = $2`, tenantID, id).
			Scan(&r.ID, &r.TenantID, &r.Module, &r.Kind, &r.Ref, &r.ContentType, &r.Size, &r.SHA256,
				&r.Status, &r.NextChunk, &r.CreatedBy, &r.CreatedAt, &r.Synthetic)
	})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, uploads.ErrNotFound) {
		return uploads.Record{}, uploads.ErrNotFound
	}
	if err != nil {
		return uploads.Record{}, uploads.ErrInternal
	}
	return r, nil
}

func (s *Store) one(ctx context.Context, tenantID, sql string, args ...any) error {
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return uploads.ErrNotFound
		}
		return nil
	})
	if errors.Is(err, uploads.ErrNotFound) {
		return err
	}
	if err != nil {
		return uploads.ErrInternal
	}
	return nil
}

// Advance implements uploads.Store; only a pending upload moves.
func (s *Store) Advance(ctx context.Context, tenantID, id string, next int) error {
	return s.one(ctx, tenantID, `UPDATE uploads SET next_chunk = $3
		WHERE tenant_id = $1 AND id = $2 AND status = 'pending'`, tenantID, id, next)
}

// SetStatus implements uploads.Store; only a pending upload closes.
func (s *Store) SetStatus(ctx context.Context, tenantID, id, status string, at time.Time) error {
	return s.one(ctx, tenantID, `UPDATE uploads SET status = $3, closed_at = $4
		WHERE tenant_id = $1 AND id = $2 AND status = 'pending'`, tenantID, id, status, at.UTC())
}

// Erase implements uploads.Store: the row keeps ids, type, size and times;
// the declared hash and the module's reference go with the bytes.
func (s *Store) Erase(ctx context.Context, tenantID, id string, at time.Time) error {
	return s.one(ctx, tenantID, `UPDATE uploads SET status = 'erased', closed_at = $3, sha256 = '', ref = ''
		WHERE tenant_id = $1 AND id = $2 AND status <> 'erased'`, tenantID, id, at.UTC())
}

// Stale implements uploads.Store.
func (s *Store) Stale(ctx context.Context, tenantID string, before time.Time) ([]string, error) {
	var out []string
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM uploads
			WHERE tenant_id = $1 AND status = 'pending' AND created_at < $2 ORDER BY created_at`, tenantID, before.UTC())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, uploads.ErrInternal
	}
	return out, nil
}

// createdBy is the user who made an upload, or NULL for a file the server
// made itself.
func createdBy(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// ByRef implements uploads.Store.
func (s *Store) ByRef(ctx context.Context, tenantID, module, kind, ref string) ([]string, error) {
	var out []string
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM uploads
			WHERE tenant_id = $1 AND module = $2 AND kind = $3 AND ref = $4 AND status <> 'erased' ORDER BY created_at`,
			tenantID, module, kind, ref)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, uploads.ErrInternal
	}
	return out, nil
}
