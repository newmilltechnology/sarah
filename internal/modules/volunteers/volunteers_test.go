package volunteers

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const desk = authz.RoleFrontDesk

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRota(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	team := k.Create(authz.RoleAdmin, "team", "", map[string]string{"name": "SYNTH Food bank"})
	if err := k.Try(desk, "team", "", map[string]string{"name": "synth food bank "}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("team name twice: %v", err)
	}
	shift := func(on, start, end, needed string) recordkit.Record {
		return k.Create(desk, "shift", team.ID, map[string]string{"title": "SYNTH sorting", "on": on, "start": start, "end": end, "needed": needed})
	}
	past := shift("2026-12-05", "09:00", "12:30", "2")
	next := shift("2026-12-12", "13:00", "16:00", "2")
	if err := k.Try(desk, "shift", team.ID, map[string]string{"title": "SYNTH x", "on": "2026-12-12", "start": "16:00", "end": "13:00", "needed": "1"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("shift ending before it starts: %v", err)
	}
	a, b, c := k.Ref("customer"), k.Ref("customer"), k.Ref("customer")
	sign := func(s recordkit.Record, v, hours string) recordkit.Record {
		return k.Create(desk, "signup", s.ID, map[string]string{"volunteer": v, "hours": hours})
	}
	pa := sign(past, a, "")
	pb := sign(past, b, "2.5")
	if err := k.Try(desk, "signup", past.ID, map[string]string{"volunteer": c}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("more people than needed: %v", err)
	}
	k.Move(desk, pa, "attended")
	k.Move(desk, pb, "attended")
	na := sign(next, a, "")
	if err := k.Try(desk, "signup", next.ID, map[string]string{"volunteer": a}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("same volunteer twice: %v", err)
	}
	if _, err := k.Svc.Move(ctx, k.As(desk), na.ID, na.Version, "attended"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("attended a shift not yet held: %v", err)
	}
	if g := k.Report(desk, "gaps"); len(g.Rows) != 1 || g.Rows[0][1] != "13:00 to 16:00" || g.Rows[0][6] != "1" {
		t.Fatalf("gaps %+v", g)
	}
	h := k.Report(desk, "hours")
	if len(h.Rows) != 2 || h.Rows[0][0] != recordkit.RefCell("customer", a) || h.Rows[0][2] != "3.50" || h.Rows[1][2] != "2.50" || h.Note != "2 volunteers, 6.00 hours." {
		t.Fatalf("hours %+v", h)
	}
	k.Move(desk, na, "cancelled")
	sign(next, b, "")
	sign(next, c, "")
	if g := k.Report(desk, "gaps"); len(g.Rows) != 0 {
		t.Fatalf("full shift still short %+v", g)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleClinician), "team", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("clinician read teams: %v", err)
	}
}
