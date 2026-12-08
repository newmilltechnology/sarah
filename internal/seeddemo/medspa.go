//go:build !assembly || a_medspa

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	medspaassembly "newmill-platform/internal/assembly/medspa"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/injectables"
	"newmill-platform/internal/recordkit"
)

// MedSpa makes one synthetic med spa over pool (the med spa build's
// migrations already applied): the care seed (an admin, the front desk and
// a provider, clients, a care team, a week of appointments, notes, the
// intake form), and the injectables log: a neurotoxin and a filler, their
// lots (one expiring within 60 days, one held for a maker's notice, so the
// recall trace has its client) and what was given to which client, and
// wasted. It is HIPAA-covered, as the med spa build is. It returns the
// spa's id and the text of its logins, which holds passwords and TOTP
// secrets: write it only to a file the caller creates, never to a log.
func MedSpa(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	c := care{business: "SYNTH Med Spa",
		seats: [3]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Provider"}},
		visit: "SYNTH Treatment", first: "SYNTH Consultation", mods: medspaassembly.Modules()}
	return careSuite(ctx, pool, fieldKey, now, medspaassembly.Full(), c, "med spa",
		[]recordkit.Spec{injectables.Spec()}, func(w *recs, cd cared) {
			m := injectables.ModuleName
			const by = "SYNTH Provider"
			toxin := w.add(m, "product", "", fields{"name": "SYNTH Neurotoxin A", "maker": "SYNTH Pharma", "type": "Neurotoxin",
				"unit": "units", "storage": "SYNTH: refrigerate at 2 to 8 C."})
			filler := w.add(m, "product", "", fields{"name": "SYNTH Filler HA", "maker": "SYNTH Aesthetics", "type": "Dermal filler",
				"unit": "syringes", "storage": "SYNTH: room temperature."})
			soon := w.add(m, "lot", toxin.ID, fields{"number": "SYNTH-NT-2401", "received": day(now, -40), "expires": day(now, 25),
				"qty": "200", "supplier": "SYNTH Pharma", "invoice": "SYNTH-INV-77"})
			w.add(m, "lot", toxin.ID, fields{"number": "SYNTH-NT-2402", "received": day(now, -5), "expires": day(now, 200), "qty": "100",
				"supplier": "SYNTH Pharma", "invoice": "SYNTH-INV-81"})
			ha := w.add(m, "lot", filler.ID, fields{"number": "SYNTH-HA-118", "received": day(now, -60), "expires": day(now, 300), "qty": "10",
				"supplier": "SYNTH Aesthetics"})
			for _, u := range []fields{
				{"on": day(now, -30), "kind": injectables.Administered, "qty": "20", "client": cd.clients[0], "area": "SYNTH forehead lines", "by": by},
				{"on": day(now, -12), "kind": injectables.Administered, "qty": "24", "client": cd.clients[1], "area": "SYNTH frown lines", "by": by},
				{"on": day(now, -12), "kind": injectables.Wasted, "qty": "4", "by": by, "note": "SYNTH: drawn up and not used."},
			} {
				w.add(m, "use", soon.ID, u)
			}
			w.add(m, "use", ha.ID, fields{"on": day(now, -20), "kind": injectables.Administered, "qty": "1", "client": cd.clients[2],
				"area": "SYNTH lips", "by": by})
			// The maker asked to hold this lot: the recall trace shows who had it.
			w.move(m, ha, "quarantined")
		})
}
