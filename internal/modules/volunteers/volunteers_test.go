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

// TestMinutesDigitsOnly: a clock time is two digits, a colon and two
// digits; a sign or any other character is not a time.
func TestMinutesDigitsOnly(t *testing.T) {
	for in, want := range map[string]int{
		"00:00": 0, "09:00": 540, "23:59": 1439,
		"+9:00": -1, "-0:-0": -1, "+1:+5": -1, "09:+5": -1, " 9:00": -1, "0x:10": -1,
		"24:00": -1, "09:60": -1, "9:00": -1, "09-00": -1, "": -1, "09:000": -1,
	} {
		if got := Minutes(in); got != want {
			t.Errorf("Minutes(%q) = %d, want %d", in, got, want)
		}
	}
	k := kittest.New(t, Spec())
	team := k.Create(authz.RoleAdmin, "team", "", map[string]string{"name": "SYNTH Front of house"})
	if err := k.Try(desk, "shift", team.ID, map[string]string{"title": "SYNTH signed", "on": "2026-12-12", "start": "+9:00", "end": "12:00", "needed": "1"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("shift starting at +9:00: %v", err)
	}
}

// TestShiftKeepsItsSignups: an edit of a shift never leaves it with more
// people than it needs, nor attendance marked on a day not yet come.
func TestShiftKeepsItsSignups(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	team := k.Create(authz.RoleAdmin, "team", "", map[string]string{"name": "SYNTH Food bank"})
	fields := func(on, needed string) map[string]string {
		return map[string]string{"title": "SYNTH sorting", "on": on, "start": "09:00", "end": "12:00", "needed": needed}
	}
	edit := func(s recordkit.Record, on, needed string) (recordkit.Record, error) {
		k.Tick()
		return k.Svc.Update(ctx, k.As(desk), s.ID, s.Version, fields(on, needed))
	}
	sign := func(s recordkit.Record) recordkit.Record {
		return k.Create(desk, "signup", s.ID, map[string]string{"volunteer": k.Ref("customer")})
	}

	// A coming shift, full: four signed up for four places.
	next := k.Create(desk, "shift", team.ID, fields("2026-12-12", "4"))
	var ups []recordkit.Record
	for i := 0; i < 4; i++ {
		ups = append(ups, sign(next))
	}
	if _, err := edit(next, "2026-12-12", "2"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("needed 2 with 4 signed up: %v", err)
	}
	if _, err := edit(next, "2026-12-12", "3"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("needed 3 with 4 signed up: %v", err)
	}
	// A cancelled signup takes no place, so one fewer is needed.
	k.Move(desk, ups[0], "cancelled")
	next, err := edit(next, "2026-12-12", "3")
	if err != nil {
		t.Fatalf("needed 3 with 3 signed up: %v", err)
	}
	// No one has attended a coming shift, so its date may move on.
	if next, err = edit(next, "2026-12-19", "5"); err != nil {
		t.Fatalf("coming shift moved on a week: %v", err)
	}

	// A held shift: one attended, one still signed up, one no-show.
	past := k.Create(desk, "shift", team.ID, fields("2026-12-05", "3"))
	pa, _, pc := sign(past), sign(past), sign(past)
	pa = k.Move(desk, pa, "attended")
	k.Move(desk, pc, "no_show")
	if _, err := edit(past, "2026-12-05", "1"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("needed 1 with one attended and one signed up: %v", err)
	}
	if past, err = edit(past, "2026-12-05", "2"); err != nil {
		t.Fatalf("needed 2 with one attended and one signed up (no-show takes no place): %v", err)
	}
	if _, err := edit(past, "2026-12-20", "2"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("held shift with attendance moved past today: %v", err)
	}
	if _, err := edit(past, "2026-12-08", "2"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("held shift with attendance moved to tomorrow: %v", err)
	}
	if past, err = edit(past, "2026-12-07", "2"); err != nil {
		t.Fatalf("held shift moved to today: %v", err)
	}
	if past, err = edit(past, "2026-12-04", "2"); err != nil {
		t.Fatalf("held shift moved a day back: %v", err)
	}
	// A status move of the shift keeps working with its signups under it.
	past = k.Move(desk, past, "done")
	past = k.Move(desk, past, "open")
	// Once the attendance is taken back, the date may move on.
	k.Move(desk, pa, "signed_up")
	if _, err := edit(past, "2026-12-20", "2"); err != nil {
		t.Fatalf("shift with no attendance moved on: %v", err)
	}
}
