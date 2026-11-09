package pgsession

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/tenancy"
)

var ErrInvalidID = errors.New("pgsession: invalid tenant id, user id or session id")

type Store struct {
	pool tenancy.Pool
}

var _ session.Store = (*Store)(nil)

func New(pool tenancy.Pool) *Store {
	return &Store{pool: pool}
}

const (
	insertSessionSQL = `INSERT INTO sessions (id, tenant_id, user_id, created_at, last_seen_at, revoked_at, mfa_verified_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	getSessionSQL = `SELECT id, tenant_id::text, user_id::text, created_at, last_seen_at, revoked_at, mfa_verified_at
		FROM sessions
		WHERE tenant_id = $1 AND id = $2`

	touchSessionSQL = `UPDATE sessions
		SET last_seen_at = $3
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`

	revokeSessionSQL = `UPDATE sessions
		SET revoked_at = $3
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`

	revokeUserSessionsSQL = `UPDATE sessions
		SET revoked_at = $3
		WHERE tenant_id = $1 AND user_id = $2 AND revoked_at IS NULL`

	markMFAVerifiedSQL = `UPDATE sessions
		SET mfa_verified_at = $3
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL AND mfa_verified_at IS NULL`

	addMFAFailureSQL = `UPDATE sessions
		SET mfa_failures = mfa_failures + 1
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL
		RETURNING mfa_failures`
)

func (s *Store) Create(ctx context.Context, sess session.Session) error {
	tenant, ok := parseCanonicalUUID(sess.TenantID)
	if !ok {
		return ErrInvalidID
	}
	user, ok := parseCanonicalUUID(sess.UserID)
	if !ok {
		return ErrInvalidID
	}
	if sess.ID == "" {
		return ErrInvalidID
	}
	var revoked any
	if sess.RevokedAt != nil {
		revoked = sess.RevokedAt.UTC()
	}
	var mfaVerified any
	if sess.MFAVerifiedAt != nil {
		mfaVerified = sess.MFAVerifiedAt.UTC()
	}
	return tenancy.WithTenant(ctx, s.pool, sess.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertSessionSQL, sess.ID, tenant, user, sess.CreatedAt.UTC(), sess.LastSeenAt.UTC(), revoked, mfaVerified)
		if err != nil {
			if isUniqueViolation(err) {
				return session.ErrInvalidSession
			}
			return fmt.Errorf("pgsession: insert session: %w", err)
		}
		return nil
	})
}

func (s *Store) Get(ctx context.Context, tenantID, id string) (session.Session, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok || id == "" {
		return session.Session{}, ErrInvalidID
	}
	var out session.Session
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		got, err := scanSession(tx.QueryRow(ctx, getSessionSQL, tenant, id))
		switch {
		case err == nil:
			out = got
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			return session.ErrInvalidSession
		default:
			return fmt.Errorf("pgsession: get session: %w", err)
		}
	})
	if err != nil {
		return session.Session{}, err
	}
	return out, nil
}

func (s *Store) Touch(ctx context.Context, tenantID, id string, at time.Time) error {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok || id == "" {
		return ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, touchSessionSQL, tenant, id, at.UTC())
		if err != nil {
			return fmt.Errorf("pgsession: touch session: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return session.ErrInvalidSession
		}
		return nil
	})
}

func (s *Store) MarkMFAVerified(ctx context.Context, tenantID, id string, at time.Time) error {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok || id == "" {
		return ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, markMFAVerifiedSQL, tenant, id, at.UTC())
		if err != nil {
			return fmt.Errorf("pgsession: mark session mfa verified: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return session.ErrInvalidSession
		}
		return nil
	})
}

func (s *Store) AddMFAFailure(ctx context.Context, tenantID, id string) (int, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok || id == "" {
		return 0, ErrInvalidID
	}
	var count int
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, addMFAFailureSQL, tenant, id).Scan(&count); err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				return session.ErrInvalidSession
			default:
				return fmt.Errorf("pgsession: add session mfa failure: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) Revoke(ctx context.Context, tenantID, id string, at time.Time) error {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok || id == "" {
		return ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, revokeSessionSQL, tenant, id, at.UTC()); err != nil {
			return fmt.Errorf("pgsession: revoke session: %w", err)
		}
		return nil
	})
}

func (s *Store) RevokeAllForUser(ctx context.Context, tenantID, userID string, at time.Time) error {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return ErrInvalidID
	}
	user, ok := parseCanonicalUUID(userID)
	if !ok {
		return ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, revokeUserSessionsSQL, tenant, user, at.UTC()); err != nil {
			return fmt.Errorf("pgsession: revoke user sessions: %w", err)
		}
		return nil
	})
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(src rowScanner) (session.Session, error) {
	var (
		out         session.Session
		revoked     pgtype.Timestamptz
		mfaVerified pgtype.Timestamptz
	)
	if err := src.Scan(&out.ID, &out.TenantID, &out.UserID, &out.CreatedAt, &out.LastSeenAt, &revoked, &mfaVerified); err != nil {
		return session.Session{}, err
	}
	out.CreatedAt = out.CreatedAt.UTC()
	out.LastSeenAt = out.LastSeenAt.UTC()
	if revoked.Valid {
		at := revoked.Time.UTC()
		out.RevokedAt = &at
	} else {
		out.RevokedAt = nil
	}
	if mfaVerified.Valid {
		at := mfaVerified.Time.UTC()
		out.MFAVerifiedAt = &at
	} else {
		out.MFAVerifiedAt = nil
	}
	return out, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func parseCanonicalUUID(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 36 {
		return b, false
	}
	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return [16]byte{}, false
			}
			continue
		}
		v, ok := hexDigit(s[i])
		if !ok {
			return [16]byte{}, false
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	return b, true
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}
