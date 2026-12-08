//go:build !assembly || a_nonprofit

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/volunteers"
)

// Nonprofit makes one synthetic nonprofit over pool (the nonprofit
// build's migrations already applied): its admin and one staff member,
// eight volunteers (customer records), two teams and three shifts: one
// this week short of people, one last week done with its hours, and one
// coming up. It is not HIPAA-covered. It returns the nonprofit's id and
// the text of its logins, which holds passwords and TOTP secrets: write it
// only to a file the caller creates, never to a log.
func Nonprofit(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Community Nonprofit",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Staff"}}, volunteers.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	m := volunteers.ModuleName
	food := w.add(m, "team", "", fields{"name": "SYNTH Food Bank", "lead": "SYNTH Staff"})
	events := w.add(m, "team", "", fields{"name": "SYNTH Events", "lead": "SYNTH Admin"})

	sort := w.add(m, "shift", food.ID, fields{"title": "SYNTH Saturday sort", "on": day(now, 3), "start": "09:00", "end": "12:00",
		"place": "SYNTH Warehouse", "needed": "4"})
	for _, v := range b.clients[0:2] {
		w.add(m, "signup", sort.ID, fields{"volunteer": v, "task": "SYNTH sorting"})
	}

	packing := w.add(m, "shift", food.ID, fields{"title": "SYNTH Weekday packing", "on": day(now, -7), "start": "13:00", "end": "16:00",
		"place": "SYNTH Warehouse", "needed": "3"})
	for i, v := range b.clients[2:5] {
		if i < 2 {
			s := w.add(m, "signup", packing.ID, fields{"volunteer": v, "task": "SYNTH packing boxes", "hours": "3.00"})
			w.move(m, s, "attended")
			continue
		}
		w.move(m, w.add(m, "signup", packing.ID, fields{"volunteer": v, "task": "SYNTH packing boxes"}), "no_show")
	}
	w.move(m, packing, "done")

	water := w.add(m, "shift", events.ID, fields{"title": "SYNTH Fun run water station", "on": day(now, 10), "start": "07:00", "end": "11:00",
		"place": "SYNTH Park, mile 2", "needed": "6"})
	for _, v := range b.clients[5:7] {
		w.add(m, "signup", water.ID, fields{"volunteer": v, "task": "SYNTH water table"})
	}
	return b.done(ctx, pool, w, "nonprofit")
}
