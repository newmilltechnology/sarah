// Package residentpg implements residentweb.Store on PostgreSQL (core
// migrations 0019 and 0020), inside tenancy.WithTenant. No row is deleted.
package residentpg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/tenancy"
)

// Store is a residentweb.Store.
type Store struct{ pool tenancy.Pool }

var _ residentweb.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

var errInternal = errors.New("residentpg: database")

func (s *Store) in(ctx context.Context, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return residentweb.ErrNotFound
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, fn)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, residentweb.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		return residentweb.ErrNotFound
	default:
		return errInternal
	}
}

func one(tag interface{ RowsAffected() int64 }, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return residentweb.ErrNotFound
	}
	return nil
}

// PutCode implements residentweb.Store.
func (s *Store) PutCode(ctx context.Context, c residentweb.Code) error {
	return s.in(ctx, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE resident_codes SET used_at = $3
			WHERE tenant_id = $1 AND resident_id = $2 AND used_at IS NULL`, c.TenantID, c.ResidentID, c.CreatedAt.UTC()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO resident_codes (id, tenant_id, resident_id, code_hmac, created_at, expires_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, c.ID, c.TenantID, c.ResidentID, c.HMAC, c.CreatedAt.UTC(), c.ExpiresAt.UTC(), c.Synthetic)
		return err
	})
}

// LiveCode implements residentweb.Store.
func (s *Store) LiveCode(ctx context.Context, tenantID, residentID string, now time.Time) (residentweb.Code, error) {
	var c residentweb.Code
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, resident_id, code_hmac, created_at, expires_at, attempts, synthetic
			FROM resident_codes WHERE tenant_id = $1 AND resident_id = $2 AND used_at IS NULL AND expires_at > $3
			ORDER BY created_at DESC LIMIT 1`, tenantID, residentID, now.UTC()).
			Scan(&c.ID, &c.TenantID, &c.ResidentID, &c.HMAC, &c.CreatedAt, &c.ExpiresAt, &c.Attempts, &c.Synthetic)
	})
	return c, err
}

// Attempt implements residentweb.Store.
func (s *Store) Attempt(ctx context.Context, tenantID, codeID string) (int, error) {
	if !ids.IsUUID(codeID) {
		return 0, residentweb.ErrNotFound
	}
	var n int
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `UPDATE resident_codes SET attempts = attempts + 1
			WHERE tenant_id = $1 AND id = $2 RETURNING attempts`, tenantID, codeID).Scan(&n)
	})
	return n, err
}

// UseCode implements residentweb.Store.
func (s *Store) UseCode(ctx context.Context, tenantID, codeID string, at time.Time) error {
	if !ids.IsUUID(codeID) {
		return residentweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE resident_codes SET used_at = $3
			WHERE tenant_id = $1 AND id = $2 AND used_at IS NULL`, tenantID, codeID, at.UTC()))
	})
}

// CodesSince implements residentweb.Store.
func (s *Store) CodesSince(ctx context.Context, tenantID, residentID string, since time.Time) (int, error) {
	var n int
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM resident_codes
			WHERE tenant_id = $1 AND resident_id = $2 AND created_at >= $3`, tenantID, residentID, since.UTC()).Scan(&n)
	})
	return n, err
}

// StartSession implements residentweb.Store.
func (s *Store) StartSession(ctx context.Context, x residentweb.Session) error {
	return s.in(ctx, x.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO resident_sessions (id, tenant_id, resident_id, token_sha256, created_at, last_seen_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, x.ID, x.TenantID, x.ResidentID, x.TokenSHA256, x.CreatedAt.UTC(), x.LastSeenAt.UTC(), x.Synthetic)
		return err
	})
}

// Session implements residentweb.Store.
func (s *Store) Session(ctx context.Context, tenantID, tokenSHA256 string) (residentweb.Session, error) {
	var x residentweb.Session
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, resident_id, token_sha256, created_at, last_seen_at, synthetic
			FROM resident_sessions WHERE tenant_id = $1 AND token_sha256 = $2 AND ended_at IS NULL`, tenantID, tokenSHA256).
			Scan(&x.ID, &x.TenantID, &x.ResidentID, &x.TokenSHA256, &x.CreatedAt, &x.LastSeenAt, &x.Synthetic)
	})
	return x, err
}

// TouchSession implements residentweb.Store.
func (s *Store) TouchSession(ctx context.Context, tenantID, id string, at time.Time) error {
	if !ids.IsUUID(id) {
		return residentweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE resident_sessions SET last_seen_at = $3
			WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`, tenantID, id, at.UTC()))
	})
}

// EndSession implements residentweb.Store.
func (s *Store) EndSession(ctx context.Context, tenantID, id string, at time.Time) error {
	if !ids.IsUUID(id) {
		return residentweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE resident_sessions SET ended_at = $3
			WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`, tenantID, id, at.UTC()))
	})
}
