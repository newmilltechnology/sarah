//go:build !assembly || a_allied

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	alliedassembly "newmill-platform/internal/assembly/allied"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/exercises"
	"newmill-platform/internal/recordkit"
)

// Allied makes one synthetic allied health practice over pool (the allied
// build's migrations already applied): the care seed (an admin, the front
// desk and a practitioner, clients, a care team, a week of appointments,
// notes, the intake form), an exercise library and two home exercise
// programs with the clients' reports, one due for review this week. It is
// HIPAA-covered, as the allied build is. It returns the practice's id and
// the text of its logins, which holds passwords and TOTP secrets: write it
// only to a file the caller creates, never to a log.
func Allied(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	c := care{business: "SYNTH Allied Health Practice",
		seats: [3]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Practitioner"}},
		visit: "SYNTH Treatment", first: "SYNTH Assessment", mods: alliedassembly.Modules()}
	return careSuite(ctx, pool, fieldKey, now, alliedassembly.Full(), c, "allied health practice",
		[]recordkit.Spec{exercises.Spec()}, func(w *recs, cd cared) {
			m := exercises.ModuleName
			lib := map[string]string{}
			for _, e := range []fields{
				{"name": "SYNTH Chin tuck", "region": "Neck", "how": "SYNTH: sit tall; draw the chin straight back; hold; relax.",
					"sets": "2", "reps": "10", "hold": "5"},
				{"name": "SYNTH Dead bug", "region": "Core", "how": "SYNTH: on the back, arms up; lower the opposite arm and leg; return.",
					"sets": "2", "reps": "8", "cautions": "SYNTH: keep the low back flat on the floor."},
				{"name": "SYNTH Heel raise", "region": "Ankle and foot", "how": "SYNTH: stand on both feet; rise onto the toes; lower slowly.",
					"sets": "3", "reps": "15"},
				{"name": "SYNTH Clamshell", "region": "Hip", "how": "SYNTH: lie on the side, knees bent; open the top knee; close.",
					"sets": "3", "reps": "12"},
			} {
				lib[e["name"]] = w.add(m, "exercise", "", e).ID
			}
			neck := w.add(m, "program", "", fields{"client": cd.clients[0], "title": "SYNTH Neck and posture", "start": day(now, -21),
				"review": day(now, 5), "goal": "SYNTH: an hour at a desk without neck pain."})
			w.add(m, "step", neck.ID, fields{"exercise": lib["SYNTH Chin tuck"], "sets": "2", "reps": "10", "hold": "5", "often": "Twice a day"})
			w.add(m, "step", neck.ID, fields{"exercise": lib["SYNTH Dead bug"], "sets": "2", "reps": "8", "often": "Once a day"})
			for _, l := range []fields{
				{"on": day(now, -14), "done": "All of it", "pain": "4"},
				{"on": day(now, -7), "done": "Some of it", "pain": "3", "note": "SYNTH: busy week."},
				{"on": day(now, -1), "done": "All of it", "pain": "2"},
			} {
				w.add(m, "log", neck.ID, l)
			}
			ankle := w.add(m, "program", "", fields{"client": cd.clients[1], "title": "SYNTH Ankle: back to running", "start": day(now, -10),
				"review": day(now, 25), "precautions": "SYNTH: stop if the pain passes 4 out of 10."})
			w.add(m, "step", ankle.ID, fields{"exercise": lib["SYNTH Heel raise"], "sets": "3", "reps": "15", "often": "Once a day"})
			w.add(m, "step", ankle.ID, fields{"exercise": lib["SYNTH Clamshell"], "sets": "3", "reps": "12", "often": "Once a day"})
			w.add(m, "log", ankle.ID, fields{"on": day(now, -3), "done": "All of it", "pain": "1"})
		})
}
