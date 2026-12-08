//go:build !assembly || a_fitness

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/workouts"
)

// Fitness makes one synthetic fitness studio over pool (the fitness
// build's migrations already applied): its admin and a trainer (the front
// desk role: trainers open member records), eight members, three
// assessments (one due for reassessment this week, one waiting on a
// doctor's clearance) and two training plans with their sessions and
// session logs. It is not HIPAA-covered. It returns the studio's id and
// the text of its logins, which holds passwords and TOTP secrets: write it
// only to a file the caller creates, never to a log.
func Fitness(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Fitness Studio",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleTrainer, "SYNTH Trainer"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}}, workouts.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	m := workouts.ModuleName
	const trainer = "SYNTH Trainer"
	for _, a := range []fields{
		{"member": b.clients[0], "on": day(now, -80), "screen": workouts.ScreenClear, "goals": "SYNTH: run 5 km without stopping.",
			"rhr": "62", "tests": "SYNTH: 12 push-ups; 40 s plank.", "by": trainer, "reassess": day(now, 7)},
		{"member": b.clients[1], "on": day(now, -10), "screen": workouts.ScreenCleared, "goals": "SYNTH: get stronger after a long break.",
			"health": "SYNTH: old shoulder strain; cleared by a doctor for full training.", "rhr": "70", "by": trainer, "reassess": day(now, 80)},
		{"member": b.clients[2], "on": day(now, -3), "screen": workouts.ScreenNotCleared, "goals": "SYNTH: walk the hills without stopping.",
			"health": "SYNTH: knee pain; waiting on a doctor's note before training.", "by": trainer, "reassess": day(now, 25)},
	} {
		w.add(m, "assessment", "", a)
	}
	run := w.add(m, "plan", "", fields{"member": b.clients[0], "title": "SYNTH 12-week 5 km plan", "goal": "SYNTH: run 5 km without stopping.",
		"start": day(now, -70), "end": day(now, 14), "per_week": "3", "trainer": trainer})
	w.add(m, "session", run.ID, fields{"name": "SYNTH Day A: run", "exercises": "SYNTH: 10 min brisk walk\nSYNTH: 3 x 5 min run, 2 min walk\nSYNTH: stretch"})
	w.add(m, "session", run.ID, fields{"name": "SYNTH Day B: strength", "exercises": "SYNTH: 3 x 10 goblet squat\nSYNTH: 3 x 10 step-up\nSYNTH: 3 x 30 s plank"})
	for _, l := range []fields{
		{"on": day(now, -6), "session": "SYNTH Day A: run", "done": "Completed", "effort": "7"},
		{"on": day(now, -4), "session": "SYNTH Day B: strength", "done": "Partly", "effort": "6", "notes": "SYNTH: stopped early; sore calf."},
		{"on": day(now, -2), "session": "SYNTH Day A: run", "done": "Missed"},
	} {
		w.add(m, "log", run.ID, l)
	}
	strength := w.add(m, "plan", "", fields{"member": b.clients[1], "title": "SYNTH strength foundations", "start": day(now, -7),
		"per_week": "2", "trainer": trainer})
	w.add(m, "session", strength.ID, fields{"name": "SYNTH Full body", "exercises": "SYNTH: 3 x 8 deadlift\nSYNTH: 3 x 8 row\nSYNTH: 3 x 8 press"})
	for _, l := range []fields{
		{"on": day(now, -5), "session": "SYNTH Full body", "done": "Completed", "effort": "6"},
		{"on": day(now, -1), "session": "SYNTH Full body", "done": "Completed", "effort": "7"},
	} {
		w.add(m, "log", strength.ID, l)
	}
	return b.done(ctx, pool, w, "fitness studio")
}
