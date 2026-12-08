//go:build !assembly || a_vet

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	vetassembly "newmill-platform/internal/assembly/vet"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/druglog"
	"newmill-platform/internal/modules/kennels"
	"newmill-platform/internal/recordkit"
)

// Vet makes one synthetic veterinary clinic over pool (the vet build's
// migrations already applied): the care seed (an admin, the front desk and
// a veterinarian, owners as clients, a care team, a week of exams, notes,
// the intake form), the boarding board, and the controlled drug log: three
// drugs, a container of each, and entries given to patients, wasted with a
// witness and corrected after a count. It is not HIPAA-covered: the vet
// build runs on the Lite core. It returns the clinic's id and the text of
// its logins, which holds passwords and TOTP secrets: write it only to a
// file the caller creates, never to a log.
func Vet(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	c := care{business: "SYNTH Veterinary Clinic",
		seats: [3]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Veterinarian"}},
		visit: "SYNTH Exam", first: "SYNTH New Patient Exam", mods: vetassembly.Modules()}
	return careSuite(ctx, pool, fieldKey, now, vetassembly.Full(), c, "veterinary clinic",
		[]recordkit.Spec{kennels.Spec(), druglog.Spec()}, func(w *recs, cd cared) {
			seedBoarding(w, now, cd.clients, "SYNTH Front Desk")
			m := druglog.ModuleName
			const vet = "SYNTH Veterinarian"
			bup := w.add(m, "drug", "", fields{"name": "SYNTH Buprenorphine", "strength": "0.3 mg/mL", "schedule": "Schedule III",
				"form": "Injectable", "unit": "mL"})
			hydro := w.add(m, "drug", "", fields{"name": "SYNTH Hydromorphone", "strength": "2 mg/mL", "schedule": "Schedule II",
				"form": "Injectable", "unit": "mL"})
			pheno := w.add(m, "drug", "", fields{"name": "SYNTH Phenobarbital", "strength": "15 mg", "schedule": "Schedule IV",
				"form": "Tablet", "unit": "tablets"})
			b1 := w.add(m, "container", bup.ID, fields{"number": "SYNTH-B-001", "lot": "SYNTH-L-77", "received": day(now, -30),
				"expires": day(now, 300), "amount": "10.00", "supplier": "SYNTH Vet Supply", "order": "SYNTH-ORD-1"})
			h1 := w.add(m, "container", hydro.ID, fields{"number": "SYNTH-H-001", "lot": "SYNTH-L-12", "received": day(now, -20),
				"expires": day(now, 400), "amount": "5.00", "supplier": "SYNTH Vet Supply", "order": "SYNTH-ORD-2"})
			p1 := w.add(m, "container", pheno.ID, fields{"number": "SYNTH-P-001", "lot": "SYNTH-L-31", "received": day(now, -60),
				"expires": day(now, 500), "amount": "100.00", "supplier": "SYNTH Vet Supply"})
			w.add(m, "entry", b1.ID, fields{"on": day(now, -10), "time": "09:15", "kind": druglog.Administered, "amount": "0.25",
				"patient": "SYNTH Biscuit", "owner": cd.clients[0], "by": vet})
			w.add(m, "entry", b1.ID, fields{"on": day(now, -10), "time": "09:20", "kind": druglog.Wasted, "amount": "0.05", "by": vet,
				"witness": "SYNTH Front Desk", "reason": "SYNTH: left in the syringe."})
			w.add(m, "entry", h1.ID, fields{"on": day(now, -2), "time": "14:40", "kind": druglog.Administered, "amount": "0.50",
				"patient": "SYNTH Rocket", "owner": cd.clients[3], "by": vet})
			w.add(m, "entry", p1.ID, fields{"on": day(now, -7), "time": "11:00", "kind": druglog.Dispensed, "amount": "30.00",
				"patient": "SYNTH Pepper", "owner": cd.clients[1], "by": vet})
			w.add(m, "entry", p1.ID, fields{"on": day(now, -1), "time": "17:30", "kind": druglog.Short, "amount": "1.00", "by": vet,
				"witness": "SYNTH Admin", "reason": "SYNTH: the count found one tablet short; reported."})
		})
}
