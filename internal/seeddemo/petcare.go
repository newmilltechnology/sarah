//go:build !assembly || a_petcare

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/kennels"
)

// PetCare makes one synthetic pet care business over pool (the pet care
// build's migrations already applied): its admin, an attendant and the
// front desk, eight owners, and the boarding board: five runs and suites,
// a dog in today with its care log, a day guest, two arrivals and a dog
// that went home last week. It is not HIPAA-covered. It returns the
// business's id and the text of its logins, which holds passwords and
// TOTP secrets: write it only to a file the caller creates, never to a
// log.
func PetCare(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Pet Care",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleMaintenanceTech, "SYNTH Attendant"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}},
		kennels.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	seedBoarding(w, now, b.clients, "SYNTH Attendant")
	return b.done(ctx, pool, w, "pet care business")
}
