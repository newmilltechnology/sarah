//go:build !assembly || a_homecare

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	homecareassembly "newmill-platform/internal/assembly/homecare"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/credentials"
	"newmill-platform/internal/recordkit"
)

// HomeCare makes one synthetic home care agency over pool (the home care
// build's migrations already applied): the care seed (an admin, the
// office and a caregiver, clients, a care team, a week of visits, notes,
// the intake form), and the staff credentials register: CPR, a TB test, a
// background check, a driver's licence and training, two of them expiring
// within 60 days and one already expired. No credential number is
// recorded, synthetic or not. It is HIPAA-covered, as the home care build
// is. It returns the agency's id and the text of its logins, which holds
// passwords and TOTP secrets: write it only to a file the caller creates,
// never to a log.
func HomeCare(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	c := care{business: "SYNTH Home Care Agency",
		seats: [3]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Office"}, {authz.RoleClinician, "SYNTH Caregiver"}},
		visit: "SYNTH Home Visit", first: "SYNTH Assessment Visit", mods: homecareassembly.Modules()}
	return careSuite(ctx, pool, fieldKey, now, homecareassembly.Full(), c, "home care agency",
		[]recordkit.Spec{credentials.Spec()}, func(w *recs, _ cared) {
			for _, cr := range []fields{
				{"person": "SYNTH Caregiver", "type": "CPR and first aid", "name": "SYNTH CPR and first aid course",
					"issuer": "SYNTH Training Center", "issued": day(now, -700), "expires": day(now, 20)},
				{"person": "SYNTH Caregiver", "type": "TB test", "issuer": "SYNTH Clinic", "issued": day(now, -300), "expires": day(now, 65)},
				{"person": "SYNTH Caregiver", "type": "Background check", "issuer": "SYNTH Screening Co", "issued": day(now, -400)},
				{"person": "SYNTH Caregiver", "type": "Driver's licence", "issuer": "SYNTH State", "issued": day(now, -1000),
					"expires": day(now, 40)},
				{"person": "SYNTH Office", "type": "CPR and first aid", "issuer": "SYNTH Training Center", "issued": day(now, -800),
					"expires": day(now, -5)},
				{"person": "SYNTH Admin", "type": "Training", "name": "SYNTH privacy and security training", "issuer": "SYNTH Agency",
					"issued": day(now, -100), "expires": day(now, 265)},
			} {
				w.add(credentials.ModuleName, "credential", "", cr)
			}
		})
}
