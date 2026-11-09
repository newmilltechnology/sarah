package pgusers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/tenancy"
)

type Store struct {
	pool tenancy.Pool
}

var _ users.Store = (*Store)(nil)

func New(pool tenancy.Pool) *Store {
	return &Store{pool: pool}
}

const (
	insertUserSQL = `INSERT INTO users
		(id, tenant_id, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, disabled_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	findUserByEmailSQL = `SELECT id::text, tenant_id::text, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, disabled_at, synthetic
		FROM users
		WHERE tenant_id = $1 AND email = $2`

	getUserSQL = `SELECT id::text, tenant_id::text, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, disabled_at, synthetic
		FROM users
		WHERE tenant_id = $1 AND id = $2`

	advanceTOTPStepSQL = `WITH target AS (
			SELECT 1 FROM users WHERE tenant_id = $1 AND id = $2
		), advanced AS (
			UPDATE users
			SET totp_last_step = $3
			WHERE tenant_id = $1 AND id = $2 AND totp_last_step < $3
			RETURNING 1
		)
		SELECT EXISTS (SELECT 1 FROM target), EXISTS (SELECT 1 FROM advanced)`
)

func (s *Store) Create(ctx context.Context, u users.User) error {
	tenant, ok := parseCanonicalUUID(u.TenantID)
	if !ok {
		return users.ErrInvalidID
	}
	id, ok := parseCanonicalUUID(u.ID)
	if !ok {
		return users.ErrInvalidID
	}
	email := users.NormalizeEmail(u.Email)
	if email == "" || strings.TrimSpace(u.DisplayName) == "" || u.PasswordHash == "" {
		return users.ErrInvalidUser
	}
	if !validRole(u.Role) {
		return users.ErrInvalidUser
	}

	var totp any
	if u.TOTPSecretEnc != nil {
		totp = u.TOTPSecretEnc
	}
	var disabled any
	if u.DisabledAt != nil {
		disabled = u.DisabledAt.UTC()
	}

	return tenancy.WithTenant(ctx, s.pool, u.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertUserSQL,
			id, tenant, email, u.DisplayName, string(u.Role), u.PasswordHash, totp, u.MFAEnabled, disabled, u.Synthetic)
		if err != nil {
			if isUniqueEmailViolation(err) {
				return users.ErrDuplicateEmail
			}
			return fmt.Errorf("pgusers: insert user: %w", err)
		}
		return nil
	})
}

func (s *Store) FindByEmail(ctx context.Context, tenantID, email string) (users.User, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return users.User{}, users.ErrInvalidID
	}
	email = users.NormalizeEmail(email)
	if email == "" {
		return users.User{}, users.ErrInvalidUser
	}

	var out users.User
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		got, err := scanUser(tx.QueryRow(ctx, findUserByEmailSQL, tenant, email))
		switch {
		case err == nil:
			out = got
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			return users.ErrNotFound
		default:
			return fmt.Errorf("pgusers: find user by email: %w", err)
		}
	})
	if err != nil {
		return users.User{}, err
	}
	return out, nil
}

func (s *Store) Get(ctx context.Context, tenantID, id string) (users.User, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return users.User{}, users.ErrInvalidID
	}
	user, ok := parseCanonicalUUID(id)
	if !ok {
		return users.User{}, users.ErrInvalidID
	}

	var out users.User
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		got, err := scanUser(tx.QueryRow(ctx, getUserSQL, tenant, user))
		switch {
		case err == nil:
			out = got
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			return users.ErrNotFound
		default:
			return fmt.Errorf("pgusers: get user: %w", err)
		}
	})
	if err != nil {
		return users.User{}, err
	}
	return out, nil
}

func (s *Store) AdvanceTOTPStep(ctx context.Context, tenantID, userID string, step int64) (bool, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return false, users.ErrInvalidID
	}
	user, ok := parseCanonicalUUID(userID)
	if !ok {
		return false, users.ErrInvalidID
	}

	var found, advanced bool
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, advanceTOTPStepSQL, tenant, user, step).Scan(&found, &advanced); err != nil {
			return fmt.Errorf("pgusers: advance totp step: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if !found {
		return false, users.ErrNotFound
	}
	return advanced, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(src rowScanner) (users.User, error) {
	var (
		out      users.User
		role     string
		totp     []byte
		disabled pgtype.Timestamptz
	)
	if err := src.Scan(&out.ID, &out.TenantID, &out.Email, &out.DisplayName, &role,
		&out.PasswordHash, &totp, &out.MFAEnabled, &disabled, &out.Synthetic); err != nil {
		return users.User{}, err
	}
	out.Role = authz.Role(role)
	if totp != nil {
		out.TOTPSecretEnc = append([]byte(nil), totp...)
	} else {
		out.TOTPSecretEnc = nil
	}
	if disabled.Valid {
		at := disabled.Time.UTC()
		out.DisabledAt = &at
	} else {
		out.DisabledAt = nil
	}
	return out, nil
}

func isUniqueEmailViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_tenant_email_key"
}

func validRole(role authz.Role) bool {
	switch role {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk:
		return true
	}
	return false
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
