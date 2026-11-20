package pgusers

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/tenancy"
)

var _ users.Admin = (*Store)(nil)

const (
	setDisabledSQL = `UPDATE users SET disabled_at = $3 WHERE tenant_id = $1 AND id = $2`

	resetSecondFactorSQL = `UPDATE users SET totp_secret_enc = NULL, mfa_enabled = false, totp_last_step = 0
		WHERE tenant_id = $1 AND id = $2`

	completeEnrollmentSQL = `UPDATE users SET password_hash = $3, totp_secret_enc = $4, mfa_enabled = true, totp_last_step = 0
		WHERE tenant_id = $1 AND id = $2 AND disabled_at IS NULL AND NOT mfa_enabled`

	userExistsSQL = `SELECT EXISTS (SELECT 1 FROM users WHERE tenant_id = $1 AND id = $2)`

	closeInvitesSQL = `UPDATE user_invites SET used_at = $3 WHERE tenant_id = $1 AND user_id = $2 AND used_at IS NULL`

	insertInviteSQL = `INSERT INTO user_invites (id, tenant_id, user_id, code_hash, created_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	openInvitesSQL = `SELECT id::text, code_hash FROM user_invites
		WHERE tenant_id = $1 AND user_id = $2 AND used_at IS NULL AND expires_at > $3
		FOR UPDATE`

	useInviteSQL = `UPDATE user_invites SET used_at = $3 WHERE tenant_id = $1 AND id = $2 AND used_at IS NULL`
)

func (s *Store) exec(ctx context.Context, tenantID, userID, sql string, args ...any) error {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return users.ErrInvalidID
	}
	user, ok := parseCanonicalUUID(userID)
	if !ok {
		return users.ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, append([]any{tenant, user}, args...)...)
		if err != nil {
			return fmt.Errorf("pgusers: update user: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return users.ErrNotFound
		}
		return nil
	})
}

// SetDisabled implements users.Admin.
func (s *Store) SetDisabled(ctx context.Context, tenantID, userID string, at *time.Time) error {
	var v any
	if at != nil {
		v = at.UTC()
	}
	return s.exec(ctx, tenantID, userID, setDisabledSQL, v)
}

// ResetSecondFactor implements users.Admin.
func (s *Store) ResetSecondFactor(ctx context.Context, tenantID, userID string) error {
	return s.exec(ctx, tenantID, userID, resetSecondFactorSQL)
}

// CompleteEnrollment implements users.Admin.
func (s *Store) CompleteEnrollment(ctx context.Context, tenantID, userID, passwordHash string, totpSealed []byte) error {
	if passwordHash == "" || len(totpSealed) == 0 {
		return users.ErrInvalidUser
	}
	err := s.exec(ctx, tenantID, userID, completeEnrollmentSQL, passwordHash, totpSealed)
	if errors.Is(err, users.ErrNotFound) {
		return users.ErrNotEnrolling
	}
	return err
}

// AddInvite implements users.Admin: in one transaction, any open code of
// the user is closed and the new one saved.
func (s *Store) AddInvite(ctx context.Context, inv users.Invite) error {
	tenant, ok1 := parseCanonicalUUID(inv.TenantID)
	user, ok2 := parseCanonicalUUID(inv.UserID)
	id, ok3 := parseCanonicalUUID(inv.ID)
	if !ok1 || !ok2 || !ok3 || len(inv.CodeHash) != 32 {
		return users.ErrInvalidID
	}
	var by any
	if inv.CreatedBy != "" {
		b, ok := parseCanonicalUUID(inv.CreatedBy)
		if !ok {
			return users.ErrInvalidID
		}
		by = b
	}
	return tenancy.WithTenant(ctx, s.pool, inv.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var found bool
		if err := tx.QueryRow(ctx, userExistsSQL, tenant, user).Scan(&found); err != nil {
			return fmt.Errorf("pgusers: find user: %w", err)
		}
		if !found {
			return users.ErrNotFound
		}
		if _, err := tx.Exec(ctx, closeInvitesSQL, tenant, user, inv.CreatedAt.UTC()); err != nil {
			return fmt.Errorf("pgusers: close setup codes: %w", err)
		}
		if _, err := tx.Exec(ctx, insertInviteSQL, id, tenant, user, inv.CodeHash, by, inv.CreatedAt.UTC(), inv.ExpiresAt.UTC()); err != nil {
			return fmt.Errorf("pgusers: save setup code: %w", err)
		}
		return nil
	})
}

// matchInvite finds the open, unexpired code matching hash, in tx.
func matchInvite(ctx context.Context, tx pgx.Tx, tenant, user [16]byte, hash []byte, at time.Time) (string, error) {
	rows, err := tx.Query(ctx, openInvitesSQL, tenant, user, at.UTC())
	if err != nil {
		return "", fmt.Errorf("pgusers: read setup codes: %w", err)
	}
	defer rows.Close()
	match := ""
	for rows.Next() {
		var id string
		var h []byte
		if err := rows.Scan(&id, &h); err != nil {
			return "", err
		}
		if subtle.ConstantTimeCompare(h, hash) == 1 {
			match = id
		}
	}
	return match, rows.Err()
}

// CheckInvite implements users.Admin.
func (s *Store) CheckInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) (bool, error) {
	tenant, ok1 := parseCanonicalUUID(tenantID)
	user, ok2 := parseCanonicalUUID(userID)
	if !ok1 || !ok2 {
		return false, users.ErrInvalidID
	}
	var ok bool
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		id, err := matchInvite(ctx, tx, tenant, user, hash, at)
		ok = id != ""
		return err
	})
	return ok, err
}

// UseInvite implements users.Admin.
func (s *Store) UseInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) error {
	tenant, ok1 := parseCanonicalUUID(tenantID)
	user, ok2 := parseCanonicalUUID(userID)
	if !ok1 || !ok2 {
		return users.ErrInvalidID
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		id, err := matchInvite(ctx, tx, tenant, user, hash, at)
		if err != nil {
			return err
		}
		if id == "" {
			return users.ErrInviteInvalid
		}
		_, err = tx.Exec(ctx, useInviteSQL, tenant, id, at.UTC())
		return err
	})
}

// OpenInvite implements users.Admin.
func (s *Store) OpenInvite(ctx context.Context, tenantID, userID string, at time.Time) (bool, error) {
	tenant, ok1 := parseCanonicalUUID(tenantID)
	user, ok2 := parseCanonicalUUID(userID)
	if !ok1 || !ok2 {
		return false, users.ErrInvalidID
	}
	var open bool
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_invites WHERE tenant_id = $1 AND user_id = $2 AND used_at IS NULL AND expires_at > $3)`,
			tenant, user, at.UTC()).Scan(&open)
	})
	return open, err
}
