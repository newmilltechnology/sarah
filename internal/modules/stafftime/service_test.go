package stafftime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

type fixture struct {
	svc           *Service
	store         *MemoryStore
	chain         *audit.MemoryStore
	now           time.Time
	tenant        string
	adm, cl, fd   authz.Actor
	vendor, other authz.Actor
	kicks         int
}

func uid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), chain: audit.NewMemoryStore(), now: at(2026, 11, 23, 9, 0), tenant: uid(t)}
	dir := users.NewMemoryStore()
	mk := func(role authz.Role, name string) authz.Actor {
		a := authz.Actor{TenantID: f.tenant, UserID: uid(t), Role: role, MFAVerified: true}
		if err := dir.Create(context.Background(), users.User{ID: a.UserID, TenantID: f.tenant, Email: name + "@example.invalid",
			DisplayName: "SYNTH " + name, Role: role, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	f.adm, f.cl, f.fd, f.vendor = mk(authz.RoleAdmin, "admin"), mk(authz.RoleClinician, "staffa"), mk(authz.RoleFrontDesk, "staffb"), mk(authz.RoleVendor, "vendor")
	f.other = authz.Actor{TenantID: uid(t), UserID: uid(t), Role: authz.RoleAdmin}
	svc, err := New(Deps{Store: f.store, Writer: audit.NewWriter(f.chain), Staff: dir, Now: func() time.Time { return f.now },
		Config: func(context.Context, string) (Config, error) { return cfg(Biweekly), nil },
		Kick:   func(string) { f.kicks++ }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func codeOf(err error) phiguard.Code { return phiguard.ClientOf(err).Code }

func (f *fixture) lastAction(t *testing.T) string {
	t.Helper()
	e, ok, err := f.chain.Last(context.Background(), f.tenant)
	if err != nil || !ok {
		t.Fatal("no audit event")
	}
	return e.Action + "/" + e.Outcome
}

func (f *fixture) work(t *testing.T, a authz.Actor, in time.Time, minutes int) {
	t.Helper()
	ctx := context.Background()
	f.now = in
	if _, err := f.svc.ClockIn(ctx, a, "SYNTH note"); err != nil {
		t.Fatalf("clock in: %v", err)
	}
	f.now = in.Add(time.Duration(minutes) * time.Minute)
	if _, err := f.svc.ClockOut(ctx, a, ""); err != nil {
		t.Fatalf("clock out: %v", err)
	}
}

func TestClockInOut(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, err := f.svc.ClockIn(ctx, f.cl, "")
	if err != nil || p.Out != nil || !p.In.Equal(f.now) || p.Source != SourceSelf {
		t.Fatalf("clock in: %+v %v", p, err)
	}
	if _, err := f.svc.ClockIn(ctx, f.cl, ""); codeOf(err) != CodeConflict {
		t.Fatalf("second clock in: %v", err)
	}
	cur, err := f.svc.Current(ctx, f.cl)
	if err != nil || cur == nil || cur.ID != p.ID {
		t.Fatal("current")
	}
	if _, err := f.svc.ClockOut(ctx, f.cl, ""); codeOf(err) != CodeConflict {
		t.Fatalf("clock out at the same instant: %v", err)
	}
	f.now = f.now.Add(90 * time.Minute)
	p, err = f.svc.ClockOut(ctx, f.cl, "SYNTH left early")
	if err != nil || p.Minutes() != 90 || p.Note != "SYNTH left early" {
		t.Fatalf("clock out: %+v %v", p, err)
	}
	if _, err := f.svc.ClockOut(ctx, f.cl, ""); codeOf(err) != CodeConflict {
		t.Fatal("clock out with none open")
	}
	if len(f.store.Events) != 2 || f.store.Events[0].Action != "stafftime.punch.clock_in" || f.kicks != 2 {
		t.Fatalf("events %v kicks %d", f.store.Events, f.kicks)
	}
	if _, err := f.svc.ClockIn(ctx, f.cl, strings.Repeat("x", MaxNote+1)); codeOf(err) != phiguard.ErrInvalid {
		t.Fatal("long note")
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.ClockIn(ctx, f.vendor, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("vendor: %v", err)
	}
	if got := f.lastAction(t); got != "stafftime.punch.refused/denied" {
		t.Fatalf("refusal audit: %s", got)
	}
	disabled := f.cl
	disabled.Disabled = true
	if _, err := f.svc.ClockIn(ctx, disabled, ""); !errors.Is(err, ErrForbidden) {
		t.Fatal("disabled")
	}
	for name, err := range map[string]error{
		"others sheet": func() error { _, e := f.svc.Timesheet(ctx, f.fd, f.cl.UserID, "2026-11-22"); return e }(),
		"approve":      func() error { _, e := f.svc.Approve(ctx, f.cl, f.cl.UserID, "2026-11-22"); return e }(),
		"reopen":       func() error { _, e := f.svc.Reopen(ctx, f.fd, f.cl.UserID, "2026-11-22", "x"); return e }(),
		"add": func() error {
			_, e := f.svc.AddPunch(ctx, f.cl, f.cl.UserID, f.now.Add(-time.Hour), f.now, "x")
			return e
		}(),
		"edit":    func() error { _, e := f.svc.EditPunch(ctx, f.cl, uid(t), f.now.Add(-time.Hour), f.now, "x"); return e }(),
		"person":  f.svc.SetPerson(ctx, f.fd, f.cl.UserID, "SYNTH-1"),
		"summary": func() error { _, e := f.svc.Summary(ctx, f.cl, "2026-11-22"); return e }(),
		"export":  func() error { _, _, e := f.svc.Export(ctx, f.fd, "2026-11-22"); return e }(),
		"again":   func() error { _, _, e := f.svc.ExportAgain(ctx, f.cl, uid(t)); return e }(),
	} {
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTimesheetSubmitApproveReopen(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.work(t, f.cl, at(2026, 11, 23, 9, 0), 480)
	if _, err := f.svc.Timesheet(ctx, f.cl, "", "2026-11-23"); codeOf(err) != phiguard.ErrInvalid {
		t.Fatal("not a period start")
	}
	ts, err := f.svc.Timesheet(ctx, f.cl, "", "2026-11-22")
	if err != nil || ts.Regular != 480 || ts.Status != StatusOpen || ts.UserID != f.cl.UserID {
		t.Fatalf("own sheet: %+v %v", ts, err)
	}
	if got := f.lastAction(t); got != "stafftime.timesheet.view/allowed" {
		t.Fatal(got)
	}
	// Approval needs a submitted sheet.
	var nr *NotReady
	if _, err := f.svc.Approve(ctx, f.adm, f.cl.UserID, "2026-11-22"); !errors.As(err, &nr) || codeOf(err) != CodeNotReady {
		t.Fatalf("approve open: %v", err)
	}
	// Submit is refused while a punch is open.
	f.now = at(2026, 11, 24, 9, 0)
	if _, err := f.svc.ClockIn(ctx, f.cl, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Submit(ctx, f.cl, "2026-11-22"); codeOf(err) != CodeNotReady {
		t.Fatalf("submit with open punch: %v", err)
	}
	f.now = f.now.Add(time.Hour)
	if _, err := f.svc.ClockOut(ctx, f.cl, ""); err != nil {
		t.Fatal(err)
	}
	ts, err = f.svc.Submit(ctx, f.cl, "2026-11-22")
	if err != nil || ts.Status != StatusSubmitted || ts.Regular != 540 {
		t.Fatalf("submit: %+v %v", ts, err)
	}
	if _, err := f.svc.Submit(ctx, f.cl, "2026-11-22"); codeOf(err) != CodeLocked {
		t.Fatal("submit twice")
	}
	// A locked period takes no new clock-in and no admin punch.
	if _, err := f.svc.ClockIn(ctx, f.cl, ""); codeOf(err) != CodeLocked {
		t.Fatalf("clock in locked: %v", err)
	}
	if _, err := f.svc.AddPunch(ctx, f.adm, f.cl.UserID, at(2026, 11, 22, 9, 0), at(2026, 11, 22, 10, 0), "SYNTH missed"); codeOf(err) != CodeLocked {
		t.Fatalf("add locked: %v", err)
	}
	ts, err = f.svc.Approve(ctx, f.adm, f.cl.UserID, "2026-11-22")
	if err != nil || ts.Status != StatusApproved || ts.ApprovedBy != f.adm.UserID {
		t.Fatalf("approve: %+v %v", ts, err)
	}
	if _, err := f.svc.Reopen(ctx, f.adm, f.cl.UserID, "2026-11-22", " "); codeOf(err) != phiguard.ErrInvalid {
		t.Fatal("reopen needs a reason")
	}
	ts, err = f.svc.Reopen(ctx, f.adm, f.cl.UserID, "2026-11-22", "SYNTH correction")
	if err != nil || ts.Status != StatusOpen {
		t.Fatalf("reopen: %+v %v", ts, err)
	}
	if _, err := f.svc.Reopen(ctx, f.adm, f.cl.UserID, "2026-11-22", "SYNTH again"); codeOf(err) != CodeConflict {
		t.Fatal("reopen open sheet")
	}
	if ts, err := f.svc.Timesheet(ctx, f.adm, f.cl.UserID, "2026-11-22"); err != nil || ts.Regular != 540 {
		t.Fatal("admin reads another's sheet")
	}
}

func TestAdminPunches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.now = at(2026, 11, 25, 12, 0)
	in, out := at(2026, 11, 23, 9, 0), at(2026, 11, 23, 17, 0)
	p, err := f.svc.AddPunch(ctx, f.adm, f.cl.UserID, in, out, "SYNTH forgot to clock in")
	if err != nil || p.Source != SourceAdmin || p.Minutes() != 480 {
		t.Fatalf("add: %+v %v", p, err)
	}
	for name, span := range map[string][2]time.Time{
		"overlap":  {at(2026, 11, 23, 16, 0), at(2026, 11, 23, 18, 0)},
		"reversed": {out, in},
		"future":   {at(2026, 11, 25, 11, 0), at(2026, 11, 25, 13, 0)},
		"too long": {at(2026, 11, 10, 0, 0), at(2026, 11, 18, 0, 0)},
	} {
		_, err := f.svc.AddPunch(ctx, f.adm, f.cl.UserID, span[0], span[1], "SYNTH")
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Close a forgotten open punch by editing it.
	f.now = at(2026, 11, 24, 8, 0)
	open, err := f.svc.ClockIn(ctx, f.cl, "")
	if err != nil {
		t.Fatal(err)
	}
	f.now = at(2026, 11, 25, 12, 0)
	ed, err := f.svc.EditPunch(ctx, f.adm, open.ID, open.In, at(2026, 11, 24, 16, 0), "SYNTH forgot to clock out")
	if err != nil || !ed.Edited || ed.Minutes() != 480 {
		t.Fatalf("edit: %+v %v", ed, err)
	}
	edits := f.store.Edits()
	if len(edits) != 1 || edits[0].OldOut != nil || edits[0].Reason != "SYNTH forgot to clock out" {
		t.Fatalf("edit kept: %+v", edits)
	}
	if _, err := f.svc.EditPunch(ctx, f.adm, uid(t), in, out, "SYNTH"); codeOf(err) != phiguard.ErrNotFound {
		t.Fatal("edit missing punch")
	}
	// Another clinic's admin cannot see the punch.
	if _, err := f.svc.EditPunch(ctx, f.other, open.ID, in, out, "SYNTH"); codeOf(err) != phiguard.ErrNotFound {
		t.Fatal("cross-tenant edit")
	}
	ts, err := f.svc.Timesheet(ctx, f.adm, f.cl.UserID, "2026-11-22")
	if err != nil || ts.Regular != 960 || !hasFlag(ts, FlagEdited) {
		t.Fatalf("sheet after edits: %+v %v", ts, err)
	}
}

func TestSummaryAndExport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for d := 23; d <= 27; d++ { // clinician: 5 x 9 h, 45 h in week one
		f.work(t, f.cl, at(2026, 11, d, 8, 0), 540)
	}
	f.work(t, f.fd, at(2026, 11, 30, 9, 0), 240)
	f.now = at(2026, 12, 6, 9, 0)

	rows, err := f.svc.Summary(ctx, f.adm, "2026-11-22")
	if err != nil || len(rows) != 3 { // admin, clinician, front desk; no vendor
		t.Fatalf("summary: %+v %v", rows, err)
	}
	// Nobody approved, nobody has a payroll ref.
	var nr *NotReady
	if _, _, err := f.svc.Export(ctx, f.adm, "2026-11-22"); !errors.As(err, &nr) || len(nr.UserIDs) != 2 {
		t.Fatalf("export not ready: %v", err)
	}
	for _, a := range []authz.Actor{f.cl, f.fd} {
		if _, err := f.svc.Submit(ctx, a, "2026-11-22"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Approve(ctx, f.adm, a.UserID, "2026-11-22"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.svc.Export(ctx, f.adm, "2026-11-22"); !errors.As(err, &nr) || len(nr.UserIDs) != 2 {
		t.Fatal("export without payroll refs")
	}
	if err := f.svc.SetPerson(ctx, f.adm, f.cl.UserID, "SYNTH 1"); codeOf(err) != phiguard.ErrInvalid {
		t.Fatal("bad ref")
	}
	if f.svc.SetPerson(ctx, f.adm, f.cl.UserID, "SYNTH-1") != nil || f.svc.SetPerson(ctx, f.adm, f.fd.UserID, "SYNTH-2") != nil {
		t.Fatal("set refs")
	}
	x, b, err := f.svc.Export(ctx, f.adm, "2026-11-22")
	if err != nil || x.Rows != 2 || len(x.SHA256) != 64 {
		t.Fatalf("export: %+v %v", x, err)
	}
	s := string(b)
	if !strings.Contains(s, "SYNTH-1,SYNTH staffa,2026-11-22,2026-12-05,2026-11-22,40.00,5.00,45.00\r\n") ||
		!strings.Contains(s, "SYNTH-2,SYNTH staffb,2026-11-22,2026-12-05,2026-11-29,4.00,0.00,4.00\r\n") {
		t.Fatalf("csv:\n%s", s)
	}
	y, b2, err := f.svc.ExportAgain(ctx, f.adm, x.ID)
	if err != nil || y.ReexportOf != x.ID || y.SHA256 != x.SHA256 || string(b2) != s {
		t.Fatalf("again: %+v %v", y, err)
	}
	z, _, err := f.svc.ExportAgain(ctx, f.adm, y.ID)
	if err != nil || z.ReexportOf != x.ID {
		t.Fatal("again of again names the first")
	}
	if _, _, err := f.svc.ExportAgain(ctx, f.other, x.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatal("cross-tenant export")
	}
	// Reopened: the file is held back again.
	if _, err := f.svc.Reopen(ctx, f.adm, f.fd.UserID, "2026-11-22", "SYNTH fix"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.ExportAgain(ctx, f.adm, x.ID); !errors.As(err, &nr) || nr.UserIDs[0] != f.fd.UserID {
		t.Fatal("again after reopen")
	}
	last := f.store.Events[len(f.store.Events)-1]
	if last.Action != "stafftime.timesheet.reopen" {
		t.Fatalf("last stored event %s", last.Action)
	}
}

type fakeSchedule struct{ calls int }

func (s *fakeSchedule) ScheduledMinutes(_ context.Context, _ authz.Actor, _ string, from, to time.Time, _ *time.Location) (map[string]int, error) {
	s.calls++
	return map[string]int{"2026-11-23": 480}, nil
}

func TestScheduleShown(t *testing.T) {
	f := newFixture(t)
	sc := &fakeSchedule{}
	f.svc.d.Schedule = sc
	ts, err := f.svc.Timesheet(context.Background(), f.cl, "", "2026-11-22")
	if err != nil || sc.calls != 1 || ts.Days[1].Scheduled == nil || *ts.Days[1].Scheduled != 480 {
		t.Fatalf("schedule: %+v %v", ts.Days[1], err)
	}
}
