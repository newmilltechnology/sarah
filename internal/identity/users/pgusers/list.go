package pgusers

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/tenancy"
)

var _ users.Lister = (*Store)(nil)

const listUsersSQL = `SELECT id::text, tenant_id::text, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, disabled_at, synthetic
	FROM users
	WHERE tenant_id = $1
	ORDER BY display_name, id`

// ListByTenant implements users.Lister.
func (s *Store) ListByTenant(ctx context.Context, tenantID string) ([]users.User, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return nil, users.ErrInvalidID
	}
	var out []users.User
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listUsersSQL, tenant)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return err
			}
			out = append(out, u)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("pgusers: list users: %w", err)
	}
	return out, nil
}
