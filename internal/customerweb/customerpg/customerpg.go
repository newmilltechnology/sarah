// Package customerpg implements customerweb.Store on PostgreSQL (core
// migrations 0019 and 0020, renamed to the customer tables by 0022), inside
// tenancy.WithTenant. No row is deleted.
package customerpg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/tenancy"
)

// Store is a customerweb.Store.
type Store struct{ pool tenancy.Pool }

var _ customerweb.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

var errInternal = errors.New("customerpg: database")

func (s *Store) in(ctx context.Context, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return customerweb.ErrNotFound
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, fn)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, customerweb.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		return customerweb.ErrNotFound
	default:
		return errInternal
	}
}

func one(tag interface{ RowsAffected() int64 }, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return customerweb.ErrNotFound
	}
	return nil
}

// PutCode implements customerweb.Store.
func (s *Store) PutCode(ctx context.Context, c customerweb.Code) error {
	return s.in(ctx, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE customer_codes SET used_at = $3
			WHERE tenant_id = $1 AND customer_id = $2 AND used_at IS NULL`, c.TenantID, c.CustomerID, c.CreatedAt.UTC()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO customer_codes (id, tenant_id, customer_id, code_hmac, created_at, expires_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, c.ID, c.TenantID, c.CustomerID, c.HMAC, c.CreatedAt.UTC(), c.ExpiresAt.UTC(), c.Synthetic)
		return err
	})
}

// LiveCode implements customerweb.Store.
func (s *Store) LiveCode(ctx context.Context, tenantID, customerID string, now time.Time) (customerweb.Code, error) {
	var c customerweb.Code
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, customer_id, code_hmac, created_at, expires_at, attempts, synthetic
			FROM customer_codes WHERE tenant_id = $1 AND customer_id = $2 AND used_at IS NULL AND expires_at > $3
			ORDER BY created_at DESC LIMIT 1`, tenantID, customerID, now.UTC()).
			Scan(&c.ID, &c.TenantID, &c.CustomerID, &c.HMAC, &c.CreatedAt, &c.ExpiresAt, &c.Attempts, &c.Synthetic)
	})
	return c, err
}

// Attempt implements customerweb.Store.
func (s *Store) Attempt(ctx context.Context, tenantID, codeID string) (int, error) {
	if !ids.IsUUID(codeID) {
		return 0, customerweb.ErrNotFound
	}
	var n int
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `UPDATE customer_codes SET attempts = attempts + 1
			WHERE tenant_id = $1 AND id = $2 RETURNING attempts`, tenantID, codeID).Scan(&n)
	})
	return n, err
}

// UseCode implements customerweb.Store.
func (s *Store) UseCode(ctx context.Context, tenantID, codeID string, at time.Time) error {
	if !ids.IsUUID(codeID) {
		return customerweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE customer_codes SET used_at = $3
			WHERE tenant_id = $1 AND id = $2 AND used_at IS NULL`, tenantID, codeID, at.UTC()))
	})
}

// CodesSince implements customerweb.Store.
func (s *Store) CodesSince(ctx context.Context, tenantID, customerID string, since time.Time) (int, error) {
	var n int
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM customer_codes
			WHERE tenant_id = $1 AND customer_id = $2 AND created_at >= $3`, tenantID, customerID, since.UTC()).Scan(&n)
	})
	return n, err
}

// StartSession implements customerweb.Store.
func (s *Store) StartSession(ctx context.Context, x customerweb.Session) error {
	return s.in(ctx, x.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO customer_sessions (id, tenant_id, customer_id, token_sha256, created_at, last_seen_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, x.ID, x.TenantID, x.CustomerID, x.TokenSHA256, x.CreatedAt.UTC(), x.LastSeenAt.UTC(), x.Synthetic)
		return err
	})
}

// Session implements customerweb.Store.
func (s *Store) Session(ctx context.Context, tenantID, tokenSHA256 string) (customerweb.Session, error) {
	var x customerweb.Session
	err := s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, customer_id, token_sha256, created_at, last_seen_at, synthetic
			FROM customer_sessions WHERE tenant_id = $1 AND token_sha256 = $2 AND ended_at IS NULL`, tenantID, tokenSHA256).
			Scan(&x.ID, &x.TenantID, &x.CustomerID, &x.TokenSHA256, &x.CreatedAt, &x.LastSeenAt, &x.Synthetic)
	})
	return x, err
}

// TouchSession implements customerweb.Store.
func (s *Store) TouchSession(ctx context.Context, tenantID, id string, at time.Time) error {
	if !ids.IsUUID(id) {
		return customerweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE customer_sessions SET last_seen_at = $3
			WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`, tenantID, id, at.UTC()))
	})
}

// EndSession implements customerweb.Store.
func (s *Store) EndSession(ctx context.Context, tenantID, id string, at time.Time) error {
	if !ids.IsUUID(id) {
		return customerweb.ErrNotFound
	}
	return s.in(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, `UPDATE customer_sessions SET ended_at = $3
			WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`, tenantID, id, at.UTC()))
	})
}
