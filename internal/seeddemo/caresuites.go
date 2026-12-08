//go:build !assembly || a_allied || a_medspa || a_homecare || a_vet

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/recordkit"
)

// careSuite makes the care business c (the care seed: staff, clients, care
// team, a week of appointments in the server's own time zone, notes, the
// intake form), then the suite's own records of specs through fill, as the
// admin, and finishes: kind names the business in the logins' text.
func careSuite(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time, hipaa bool, c care, kind string,
	specs []recordkit.Spec, fill func(w *recs, cd cared)) (string, string, error) {
	cd, err := seedCare(ctx, pool, fieldKey, time.Local, now, hipaa, c)
	if err != nil {
		return "", "", err
	}
	k, err := newKit(pool, fieldKey, cd.data.Clients, now, specs...)
	if err != nil {
		return "", "", err
	}
	w := &recs{ctx: ctx, k: k, a: cd.admin}
	fill(w, cd)
	if w.err != nil {
		return "", "", w.err
	}
	return finish(ctx, pool, cd.id, kind, cd.people)
}
