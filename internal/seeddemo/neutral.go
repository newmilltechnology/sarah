//go:build !assembly || a_neutral

package seeddemo

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
)

// Neutral makes one synthetic neutral business over pool (the neutral
// build's migrations already applied): an admin and one staff member at
// the front desk, the neutral build's two roles, and nothing else. It is
// not HIPAA-covered. It returns the business id and the text of its two
// logins, which holds passwords and TOTP secrets: write it only to a file
// the caller creates, never to a log.
func Neutral(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte) (string, string, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Business", false, []seat{
		{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Staff"}})
	if err != nil {
		return "", "", err
	}
	return id, credentialsText("business", id, people), nil
}
