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

// The target counts the plan's days in the window only: from the later of
// its start and the window's first day to the earlier of its end and today.
func TestAttendanceTargetStopsAtPlanEnd(t *testing.T) {
	k := kittest.New(t, Spec())
	// The review's case: today 2026-12-07, the window from 2026-11-10; the
	// plan runs 2026-10-01 to 2026-11-20, 3 a week, so 11 days in the
	// window and a target of 3*11/7 = 4. Four done is 100%.
	ended := k.Create(trainer, "plan", "", map[string]string{"member": k.Ref("customer"), "title": "SYNTH ended block",
		"start": "2026-10-01", "end": "2026-11-20", "per_week": "3", "trainer": "SYNTH A"})
	for _, d := range []string{"2026-11-12", "2026-11-14", "2026-11-17", "2026-11-19"} {
		k.Create(trainer, "log", ended.ID, map[string]string{"on": d, "done": "Completed"})
	}
	// Sessions logged after the plan ended, while it is still active, count
	// neither as done nor as missed: they are outside the target's days.
	for _, d := range []string{"2026-11-24", "2026-12-01", "2026-12-03"} {
		k.Create(trainer, "log", ended.ID, map[string]string{"on": d, "done": "Completed"})
	}
	k.Create(trainer, "log", ended.ID, map[string]string{"on": "2026-12-05", "done": "Missed"})
	// An end after today counts to today: 28 days, a target of 12.
	k.Create(trainer, "plan", "", map[string]string{"member": k.Ref("customer"), "title": "SYNTH long block",
		"start": "2026-10-01", "end": "2027-01-31", "per_week": "3", "trainer": "SYNTH B"})
	// An end on today counts today: 28 days again.
	k.Create(trainer, "plan", "", map[string]string{"member": k.Ref("customer"), "title": "SYNTH ends today",
		"start": "2026-11-01", "end": "2026-12-07", "per_week": "3", "trainer": "SYNTH C"})
	// An end before the window has no days in it: no target, no percentage.
	k.Create(trainer, "plan", "", map[string]string{"member": k.Ref("customer"), "title": "SYNTH old block",
		"start": "2026-09-01", "end": "2026-11-09", "per_week": "3", "trainer": "SYNTH D"})
	// A start and an end both inside the window: 2026-11-15 to 2026-11-28,
	// 14 days, a target of 6.
	k.Create(trainer, "plan", "", map[string]string{"member": k.Ref("customer"), "title": "SYNTH short block",
		"start": "2026-11-15", "end": "2026-11-28", "per_week": "3", "trainer": "SYNTH E"})
	a := k.Report(trainer, "attendance")
	want := map[string][2]string{
		"SYNTH ended block": {"4", "100%"},
		"SYNTH long block":  {"12", "0%"},
		"SYNTH ends today":  {"12", "0%"},
		"SYNTH old block":   {"0", ""},
		"SYNTH short block": {"6", "0%"},
	}
	if len(a.Rows) != len(want) {
		t.Fatalf("attendance rows %+v", a.Rows)
	}
	for _, r := range a.Rows {
		w, ok := want[r[1]]
		if !ok || r[5] != w[0] || r[6] != w[1] {
			t.Errorf("plan %q: target %q, of target %q; want %q, %q", r[1], r[5], r[6], w[0], w[1])
		}
	}
	if a.Rows[0][1] != "SYNTH ended block" || a.Rows[0][3] != "4" || a.Rows[0][4] != "0" {
		t.Fatalf("ended block's row %+v", a.Rows[0])
	}
}

// The trainer role reads and writes the training records as the admin and
// the front desk do; the other suites' roles get nothing.
func TestTrainerRole(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	m := k.Ref("customer")
	for _, r := range []authz.Role{authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleTrainer} {
		k.Create(r, "assessment", "", map[string]string{"member": m, "on": "2026-12-01", "screen": ScreenClear, "reassess": "2026-12-15"})
		p := k.Create(r, "plan", "", map[string]string{"member": m, "title": "SYNTH plan " + string(r), "start": "2026-12-01", "per_week": "2"})
		k.Create(r, "log", p.ID, map[string]string{"on": "2026-12-02", "done": "Completed", "effort": "6"})
		if _, err := k.Svc.List(ctx, k.As(r), "assessment", recordkit.ListQuery{}); err != nil {
			t.Fatalf("%s list assessments: %v", r, err)
		}
		if rep := k.Report(r, "reassess"); len(rep.Rows) != 1 {
			t.Fatalf("%s reassess %+v", r, rep)
		}
	}
	for _, r := range []authz.Role{authz.RoleTechnician, authz.RoleAttendant, authz.RoleInstructor, authz.RoleMaintenanceTech, authz.RoleVendor, authz.RoleClinician} {
		if _, err := k.Svc.List(ctx, k.As(r), "assessment", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s read assessments: %v", r, err)
		}
		if err := k.Try(r, "plan", "", map[string]string{"member": m, "title": "SYNTH refused", "start": "2026-12-01", "per_week": "2"}); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s wrote a plan: %v", r, err)
		}
		if _, err := k.Svc.Report(ctx, k.As(r), "attendance"); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s read attendance: %v", r, err)
		}
	}
}
