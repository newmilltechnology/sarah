package classes

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

func uid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func codeOf(err error) phiguard.Code { return phiguard.ClientOf(err).Code }

type fixture struct {
	svc                        *Service
	store                      *MemoryStore
	adm, desk, coach, other    authz.Actor
	ven                        authz.Actor
	parent, child, kid2, alone string
	hidden, levelOK            string
	now                        time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore()}
	ten := uid(t)
	actor := func(r authz.Role) authz.Actor {
		return authz.Actor{TenantID: ten, UserID: uid(t), Role: r, MFAVerified: true}
	}
	f.adm, f.desk, f.coach, f.other, f.ven = actor(authz.RoleAdmin), actor(authz.RoleFrontDesk), actor(authz.RoleClinician),
		actor(authz.RoleClinician), actor(authz.RoleVendor)
	f.parent, f.child, f.kid2, f.alone, f.hidden, f.levelOK = uid(t), uid(t), uid(t), uid(t), uid(t), uid(t)
	staff := map[string]bool{f.coach.UserID: true, f.other.UserID: true}
	f.now = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	svc, err := New(Deps{Store: f.store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		Customers: func(_ context.Context, _ authz.Actor, id string) error {
			if id == f.hidden {
				return errors.New("no")
			}
			return nil
		},
		Staff: func(_ context.Context, _ string, id string) error {
			if !staff[id] {
				return errors.New("no")
			}
			return nil
		},
		ActsFor: func(_ context.Context, _ string, guardian, attendee string) error {
			if guardian == f.parent && (attendee == f.child || attendee == f.kid2) {
				return nil
			}
			return errors.New("no")
		},
		Eligible: func(_ context.Context, _ string, attendee, level string) error {
			if attendee == f.child && level == f.levelOK {
				return nil
			}
			return errors.New("no")
		},
		Now:   func() time.Time { return f.now },
		Today: func() time.Time { return time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func (f *fixture) class(t *testing.T, in ClassInput, weeks int) (Class, []Session) {
	t.Helper()
	ctx := context.Background()
	c, err := f.svc.CreateClass(ctx, f.adm, in)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.Schedule(ctx, f.desk, c.ID, ScheduleInput{Start: time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC), Minutes: 45, Weeks: weeks})
	if err != nil {
		t.Fatal(err)
	}
	return c, list
}

func TestNewNeedsDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("empty deps")
	}
}

func TestCap(t *testing.T) {
	for _, c := range []struct {
		class Class
		want  int
	}{
		{Class{Capacity: 10}, 10},
		{Class{Capacity: 10, PerStaff: 4}, 10},
		{Class{Capacity: 10, PerStaff: 4, StaffIDs: []string{"a"}}, 4},
		{Class{Capacity: 10, PerStaff: 4, StaffIDs: []string{"a", "b", "c"}}, 10},
	} {
		if got := c.class.Cap(); got != c.want {
			t.Errorf("%+v: %d", c.class, got)
		}
	}
}

func TestClassesAndSchedule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.svc.CreateClass(ctx, f.desk, ClassInput{Title: "SYNTH", Capacity: 4}); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("desk creates: %v", err)
	}
	for _, in := range []ClassInput{
		{Title: "", Capacity: 4},
		{Title: "SYNTH", Capacity: 0},
		{Title: "SYNTH", Capacity: 4, PerStaff: -1},
		{Title: "SYNTH", Capacity: 4, StaffIDs: []string{f.desk.UserID}},
		{Title: "SYNTH", Capacity: 4, LevelRef: "beginner"},
		{Title: "SYNTH\nTwo", Capacity: 4},
	} {
		if _, err := f.svc.CreateClass(ctx, f.adm, in); codeOf(err) != phiguard.ErrInvalid {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	c, list := f.class(t, ClassInput{Title: "SYNTH Swim 1", Location: "SYNTH Pool", StaffIDs: []string{f.coach.UserID}, Capacity: 8,
		PerStaff: 4}, 3)
	if len(list) != 3 || !list[1].StartsAt.Equal(list[0].StartsAt.AddDate(0, 0, 7)) {
		t.Fatalf("sessions %+v", list)
	}
	if _, err := f.svc.Schedule(ctx, f.coach, c.ID, ScheduleInput{Start: f.now.Add(time.Hour), Minutes: 30, Weeks: 1}); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("coach schedules: %v", err)
	}
	if _, err := f.svc.Schedule(ctx, f.desk, c.ID, ScheduleInput{Start: f.now.Add(time.Hour), Minutes: 30, Weeks: MaxWeeks + 1}); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("too many weeks: %v", err)
	}
	got, err := f.svc.Sessions(ctx, f.coach, "2026-12-08", "2026-12-15")
	if err != nil || len(got) != 2 {
		t.Fatalf("sessions %d %v", len(got), err)
	}
	if _, err := f.svc.Sessions(ctx, f.ven, "2026-12-08", "2026-12-15"); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("vendor lists: %v", err)
	}
	if _, err := f.svc.Sessions(ctx, f.desk, "2026-12-08", "2027-06-01"); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("long range: %v", err)
	}
	mine, err := f.svc.Teaching(ctx, f.coach, "2026-12-08")
	if err != nil || len(mine) != 1 {
		t.Fatalf("teaching %d %v", len(mine), err)
	}
	if mine, _ := f.svc.Teaching(ctx, f.other, "2026-12-08"); len(mine) != 0 {
		t.Fatalf("other teaches %d", len(mine))
	}
	if _, err := f.svc.Roster(ctx, f.other, list[0].ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("other's roster: %v", err)
	}
	cs, err := f.svc.CancelSession(ctx, f.desk, list[2].ID, 1)
	if err != nil || cs.Status != SessionCancelled {
		t.Fatalf("cancel session %+v %v", cs, err)
	}
	if _, err := f.svc.Book(ctx, f.desk, list[2].ID, f.alone); !errors.Is(err, ErrConflict) {
		t.Fatalf("book cancelled session: %v", err)
	}
}

func TestBookingWaitlistAndCap(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c, list := f.class(t, ClassInput{Title: "SYNTH Swim 1", StaffIDs: []string{f.coach.UserID}, Capacity: 8, PerStaff: 2}, 2)
	ss := list[0]
	var seats []Seat
	for i := 0; i < 3; i++ {
		st, err := f.svc.Book(ctx, f.desk, ss.ID, uid(t))
		if err != nil {
			t.Fatal(err)
		}
		seats = append(seats, st)
	}
	if seats[0].Status != SeatBooked || seats[1].Status != SeatBooked || seats[2].Status != SeatWaiting {
		t.Fatalf("statuses %s %s %s", seats[0].Status, seats[1].Status, seats[2].Status)
	}
	if _, err := f.svc.Book(ctx, f.desk, ss.ID, seats[0].AttendeeRef); !errors.Is(err, ErrConflict) {
		t.Fatalf("twice: %v", err)
	}
	if _, err := f.svc.Book(ctx, f.desk, ss.ID, f.hidden); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("hidden customer: %v", err)
	}
	if _, err := f.svc.Book(ctx, f.coach, ss.ID, f.alone); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("coach books: %v", err)
	}
	can, err := f.svc.CancelSeat(ctx, f.desk, seats[0].ID, 1)
	if err != nil || can.Seat.Status != SeatCancelled || len(can.Promoted) != 1 || can.Promoted[0].ID != seats[2].ID {
		t.Fatalf("cancel %+v %v", can, err)
	}
	// A second instructor raises the cap; filling books the waitlist.
	w, err := f.svc.Book(ctx, f.desk, ss.ID, uid(t))
	if err != nil || w.Status != SeatWaiting {
		t.Fatalf("wait %+v %v", w, err)
	}
	if _, err := f.svc.UpdateClass(ctx, f.adm, c.ID, 1, ClassInput{Title: c.Title, StaffIDs: []string{f.coach.UserID, f.other.UserID},
		Capacity: 8, PerStaff: 2, Active: true}); err != nil {
		t.Fatal(err)
	}
	filled, err := f.svc.Fill(ctx, f.desk, ss.ID)
	if err != nil || len(filled) != 1 || filled[0].ID != w.ID {
		t.Fatalf("fill %+v %v", filled, err)
	}
	r, err := f.svc.Roster(ctx, f.coach, ss.ID)
	if err != nil || r.Cap != 4 || r.Session.Booked != 3 || len(r.Seats) != 4 || r.Seats[3].Status != SeatCancelled {
		t.Fatalf("roster %+v %v", r, err)
	}

	// Marking waits until an hour before the start.
	if _, err := f.svc.Mark(ctx, f.coach, seats[1].ID, 1, SeatAttended); !errors.Is(err, ErrConflict) {
		t.Fatalf("early mark: %v", err)
	}
	f.now = ss.StartsAt.Add(-30 * time.Minute)
	if _, err := f.svc.Mark(ctx, f.other, seats[1].ID, 1, SeatAttended); err != nil {
		t.Fatalf("second instructor marks: %v", err)
	}
	m, err := f.svc.Mark(ctx, f.coach, seats[2].ID, seats[2].Version+1, SeatMissed)
	if err != nil || m.Status != SeatMissed || m.MarkedBy != f.coach.UserID {
		t.Fatalf("mark %+v %v", m, err)
	}
	if _, err := f.svc.Mark(ctx, f.coach, seats[2].ID, m.Version, "late"); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("bad mark: %v", err)
	}
	f.now = ss.StartsAt.Add(time.Minute)
	if _, err := f.svc.Book(ctx, f.desk, ss.ID, uid(t)); !errors.Is(err, ErrConflict) {
		t.Fatalf("book started session: %v", err)
	}
}

func TestEnrolAndLevel(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, list := f.class(t, ClassInput{Title: "SYNTH Term", Capacity: 1}, 4)
	if _, err := f.svc.Book(ctx, f.desk, list[1].ID, f.alone); err != nil {
		t.Fatal(err)
	}
	seats, err := f.svc.Enrol(ctx, f.desk, list[0].ClassID, f.alone)
	if err != nil || len(seats) != 3 {
		t.Fatalf("enrol %d %v", len(seats), err)
	}
	other, err := f.svc.Enrol(ctx, f.desk, list[0].ClassID, f.kid2)
	if err != nil || len(other) != 4 || other[0].Status != SeatWaiting {
		t.Fatalf("enrol full %+v %v", other, err)
	}
	_, ok := f.class(t, ClassInput{Title: "SYNTH Level 2", Capacity: 4, LevelRef: f.levelOK}, 1)
	if _, err := f.svc.Book(ctx, f.desk, ok[0].ID, f.child); err != nil {
		t.Fatalf("right level: %v", err)
	}
	_, lv := f.class(t, ClassInput{Title: "SYNTH Level 3", Capacity: 4, LevelRef: uid(t)}, 1)
	if _, err := f.svc.Book(ctx, f.desk, lv[0].ID, f.child); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("wrong level: %v", err)
	}
}

func TestGuardianBooksForAChild(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, list := f.class(t, ClassInput{Title: "SYNTH Swim 2", Capacity: 1, LevelRef: f.levelOK}, 1)
	ss := list[0]
	parent := Customer{TenantID: f.desk.TenantID, CustomerID: f.parent}
	open, err := f.svc.Openings(ctx, parent, "2026-12-08", "2026-12-08")
	if err != nil || len(open) != 1 || open[0].Free != 1 || !open[0].Level {
		t.Fatalf("openings %+v %v", open, err)
	}
	if _, err := f.svc.BookFor(ctx, parent, ss.ID, f.alone); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("stranger's child: %v", err)
	}
	if _, err := f.svc.BookFor(ctx, parent, ss.ID, f.kid2); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("kid2 not at level: %v", err)
	}
	st, err := f.svc.BookFor(ctx, parent, ss.ID, f.child)
	if err != nil || st.GuardianRef != f.parent || st.AttendeeRef != f.child || st.Status != SeatBooked || st.BookedBy != "" {
		t.Fatalf("book for child %+v %v", st, err)
	}
	mine, err := f.svc.SeatsFor(ctx, parent, []string{f.child}, "2026-12-01", "2026-12-31")
	if err != nil || len(mine) != 1 {
		t.Fatalf("seats %d %v", len(mine), err)
	}
	if _, err := f.svc.SeatsFor(ctx, parent, []string{f.alone}, "2026-12-01", "2026-12-31"); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("stranger's seats: %v", err)
	}
	stranger := Customer{TenantID: f.desk.TenantID, CustomerID: f.alone}
	if _, err := f.svc.CancelFor(ctx, stranger, st.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("stranger cancels: %v", err)
	}
	can, err := f.svc.CancelFor(ctx, parent, st.ID)
	if err != nil || can.Seat.Status != SeatCancelled {
		t.Fatalf("cancel %+v %v", can, err)
	}
	if _, err := f.svc.Openings(ctx, Customer{}, "2026-12-08", "2026-12-08"); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("no customer: %v", err)
	}
}

func TestNoGuardianLinkMeansSelfOnly(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.d.ActsFor, f.svc.d.Eligible = nil, nil
	_, list := f.class(t, ClassInput{Title: "SYNTH Open", Capacity: 2}, 1)
	parent := Customer{TenantID: f.desk.TenantID, CustomerID: f.parent}
	if _, err := f.svc.BookFor(ctx, parent, list[0].ID, f.child); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("no link: %v", err)
	}
	if _, err := f.svc.BookFor(ctx, parent, list[0].ID, f.parent); err != nil {
		t.Fatalf("self: %v", err)
	}
	_, lv := f.class(t, ClassInput{Title: "SYNTH Levelled", Capacity: 2, LevelRef: f.levelOK}, 1)
	if _, err := f.svc.Book(ctx, f.desk, lv[0].ID, f.child); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("no level source: %v", err)
	}
}

// A guardian sees, for one child, the open classes and only the levelled
// classes that child meets; for someone they do not act for, nothing.
func TestOpeningsFor(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.class(t, ClassInput{Title: "SYNTH Open swim", Capacity: 4}, 1)
	f.class(t, ClassInput{Title: "SYNTH Level 2", Capacity: 4, LevelRef: f.levelOK}, 1)
	f.class(t, ClassInput{Title: "SYNTH Level 3", Capacity: 4, LevelRef: uid(t)}, 1)
	cu := Customer{TenantID: f.adm.TenantID, CustomerID: f.parent}
	titles := func(attendee string) map[string]bool {
		t.Helper()
		list, err := f.svc.OpeningsFor(ctx, cu, attendee, "2026-12-07", "2026-12-31")
		if err != nil {
			t.Fatalf("OpeningsFor: %v", err)
		}
		out := map[string]bool{}
		for _, o := range list {
			out[o.Title] = true
		}
		return out
	}
	if got := titles(f.child); !got["SYNTH Open swim"] || !got["SYNTH Level 2"] || got["SYNTH Level 3"] || len(got) != 2 {
		t.Fatalf("child's openings = %v", got)
	}
	if got := titles(f.kid2); !got["SYNTH Open swim"] || len(got) != 1 {
		t.Fatalf("second child's openings = %v", got)
	}
	if _, err := f.svc.OpeningsFor(ctx, cu, f.alone, "2026-12-07", "2026-12-31"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone the parent does not act for: %v", err)
	}
}
