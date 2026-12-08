package workouts

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const trainer = authz.RoleFrontDesk

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTraining(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	m1, m2 := k.Ref("customer"), k.Ref("customer")
	k.Create(trainer, "assessment", "", map[string]string{"member": m1, "on": "2026-09-01", "screen": ScreenClear, "reassess": "2026-12-01"})
	k.Create(trainer, "assessment", "", map[string]string{"member": m2, "on": "2026-06-01", "screen": ScreenCleared, "reassess": "2026-09-01"})
	k.Create(trainer, "assessment", "", map[string]string{"member": m2, "on": "2026-11-20", "screen": ScreenCleared, "reassess": "2027-02-20"})
	if r := k.Report(trainer, "reassess"); len(r.Rows) != 1 || r.Rows[0][1] != "overdue" || r.Rows[0][2] != recordkit.RefCell("customer", m1) {
		t.Fatalf("reassess %+v", r)
	}
	if err := k.Try(trainer, "assessment", "", map[string]string{"member": m1, "on": "2026-12-07", "screen": ScreenClear, "reassess": "2026-12-07"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("reassess on the day: %v", err)
	}
	p := k.Create(trainer, "plan", "", map[string]string{"member": m1, "title": "SYNTH strength block", "start": "2026-11-10", "per_week": "3"})
	k.Create(trainer, "session", p.ID, map[string]string{"name": "SYNTH Day A", "exercises": "SYNTH squat 3x8\nSYNTH row 3x10"})
	for _, d := range []string{"2026-11-12", "2026-11-19", "2026-11-26", "2026-12-03"} {
		if err := k.Try(trainer, "log", p.ID, map[string]string{"on": d, "session": "SYNTH Day A", "done": "Completed", "effort": "7"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.Try(trainer, "log", p.ID, map[string]string{"on": "2026-12-05", "done": "Missed", "effort": "3"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("missed with effort: %v", err)
	}
	k.Create(trainer, "log", p.ID, map[string]string{"on": "2026-12-05", "done": "Missed"})
	if err := k.Try(trainer, "log", p.ID, map[string]string{"on": "2026-11-01", "done": "Completed"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("log before the plan starts: %v", err)
	}
	// 28 days back from 2026-12-07 is 2026-11-10, the start: 28 days, 3 a week.
	if a := k.Report(trainer, "attendance"); len(a.Rows) != 1 || a.Rows[0][3] != "4" || a.Rows[0][4] != "1" || a.Rows[0][5] != "12" || a.Rows[0][6] != "33%" {
		t.Fatalf("attendance %+v", a)
	}
	p = k.Move(trainer, p, "stopped")
	if err := k.Try(trainer, "log", p.ID, map[string]string{"on": "2026-12-07", "done": "Completed"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("log on a stopped plan: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleMaintenanceTech), "assessment", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("field role read assessments: %v", err)
	}
}
