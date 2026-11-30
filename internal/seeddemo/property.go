//go:build !assembly || a_property

package seeddemo

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
)

// Property makes one synthetic property company over pool (the property
// build's migrations already applied): its admin and one maintenance
// tech. The property module has no seed functions of its own, so no
// property, unit or resident is made here; the admin adds them in the
// window. It is not HIPAA-covered. It returns the company id and the
// text of its two logins, which holds passwords and TOTP secrets: write
// it only to a file the caller creates, never to a log.
func Property(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte) (string, string, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Property Company", false, []seat{
		{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleMaintenanceTech, "SYNTH Maintenance Tech"}})
	if err != nil {
		return "", "", err
	}
	return id, credentialsText("property company", id, people), nil
}
