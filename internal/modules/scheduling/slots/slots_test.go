package slots_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
)

// Every fixture here is invented: ids come from seeds carrying the SYNTH tag,
// every appointment carries Synthetic true, and no real client, clinician or
// tenant is named anywhere.

// The memory appointment store of the Scheduling module satisfies slots.Booked,
// so the PostgreSQL stores and the in-memory ones both fit the interface the
// Finder reads. This check sits in the external test on purpose: schedsvc
// reaches clientrecord's published reader, and that import must not become one
// of slots' own.
var _ slots.Booked = (*schedsvc.MemoryStore)(nil)

// Free hands back intervals and nothing else, so no field of an appointment,
// and no client reference, can travel out of the Finder in a return value. This
// assertion pins the whole signature.
var _ = func(f *slots.Finder) func(
	context.Context, string, string, *time.Location, time.Time, time.Time,
	time.Duration, time.Duration,
) ([]availability.Interval, error) {
	return f.Free
}

var (
	_ slots.Hours  = (*fakeHours)(nil)
	_ slots.Booked = (*countingBooked)(nil)
)

// mondayUTC is 2026-11-02, a Monday, at 00:00 UTC.
var mondayUTC = time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)

// mondayRule is a Monday morning clinic session on the clinic's own clock.
var mondayRule = availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "12:00"}

// fakeHours is an in-memory slots.Hours that counts what it is asked for.
type fakeHours struct {
	rules      []availability.WeeklyRule
	exceptions []availability.Exception
	rulesErr   error
	excErr     error

	rulesCalls int
	excCalls   int
	seenTenant string
	seenClinic string
	seenFrom   time.Time
	seenTo     time.Time
}

func (f *fakeHours) Rules(_ context.Context, tenantID, clinicianID string) ([]availability.WeeklyRule, error) {
	f.rulesCalls++
	f.seenTenant, f.seenClinic = tenantID, clinicianID
	if f.rulesErr != nil {
		return nil, f.rulesErr
	}
	return f.rules, nil
}

func (f *fakeHours) Exceptions(_ context.Context, tenantID, clinicianID string, from, to time.Time) ([]availability.Exception, error) {
	f.excCalls++
	f.seenTenant, f.seenClinic = tenantID, clinicianID
	f.seenFrom, f.seenTo = from, to
	if f.excErr != nil {
		return nil, f.excErr
	}
	return f.exceptions, nil
}

// countingBooked is the schedsvc in-memory appointment store behind
// slots.Booked, counting the calls it receives and able to fail on request.
type countingBooked struct {
	store   *schedsvc.MemoryStore
	err     error
	calls   int
	seenFrm time.Time
	seenTo  time.Time
}

func (c *countingBooked) ListForClinician(ctx context.Context, tenantID, clinicianID string, from, to time.Time) ([]scheduling.Appointment, error) {
	c.calls++
	c.seenFrm, c.seenTo = from, to
	if c.err != nil {
		return nil, c.err
	}
	return c.store.ListForClinician(ctx, tenantID, clinicianID, from, to)
}

// fixture is one Finder over a fake Hours and the memory appointment store, in
// one invented tenant and clinic.
type fixture struct {
	hours       *fakeHours
	booked      *countingBooked
	store       *schedsvc.MemoryStore
	finder      *slots.Finder
	tenantID    string
	clinicianID string
}

// newFixture wires a Finder over a fake Hours carrying the given rules and
// exceptions, and the schedsvc memory store as Booked.
func newFixture(t *testing.T, rules []availability.WeeklyRule, exceptions []availability.Exception) *fixture {
	t.Helper()
	f := &fixture{
		hours:       &fakeHours{rules: rules, exceptions: exceptions},
		store:       schedsvc.NewMemoryStore(),
		tenantID:    synthID(t, "SYNTH tenant"),
		clinicianID: synthID(t, "SYNTH clinician"),
	}
	f.booked = &countingBooked{store: f.store}
	find, err := slots.New(f.hours, f.booked)
	if err != nil {
		t.Fatalf("slots.New: %v", err)
	}
	f.finder = find
	return f
}

// book stores one invented appointment of the given status, starting at the RFC
// 3339 UTC stamp and lasting length.
func (f *fixture) book(t *testing.T, seed, start string, length time.Duration, status scheduling.Status) {
	t.Helper()
	from := utc(t, start)
	a := scheduling.Appointment{
		ID:          synthID(t, "SYNTH Appt "+seed),
		TenantID:    f.tenantID,
		ClinicianID: f.clinicianID,
		ClientRef:   synthID(t, "SYNTH Client "+seed),
		TypeID:      synthID(t, "SYNTH Type "+seed),
		Start:       from,
		End:         from.Add(length),
		Status:      status,
		Synthetic:   true,
		CreatedAt:   from,
		UpdatedAt:   from,
	}
	if err := f.store.Put(a); err != nil {
		t.Fatalf("store synthetic appointment: %v", err)
	}
}

// calls is how many times this fixture's sources were read in total.
func (f *fixture) calls() int {
	return f.hours.rulesCalls + f.hours.excCalls + f.booked.calls
}

// synthID derives one invented uuid v4 string from a seed carrying the SYNTH
// tag, so ids repeat run to run and are never real.
func synthID(t *testing.T, seed string) string {
	t.Helper()
	if !strings.HasPrefix(seed, "SYNTH") {
		t.Fatalf("test bug: seed %q does not carry the SYNTH tag", seed)
	}
	sum := sha256.Sum256([]byte("SYNTH SLOTSFINDER " + seed))
	b := sum[:16]
	b[6] = b[6]&0x0F | 0x40 // version 4
	b[8] = b[8]&0x3F | 0x80 // variant 1
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// utc parses an RFC 3339 UTC stamp such as "2026-11-02T09:00:00Z".
func utc(t *testing.T, stamp string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("test bug: cannot read UTC time %q: %v", stamp, err)
	}
	return v.UTC()
}

// wantSlots turns "start/end" RFC 3339 UTC stamps into intervals.
func wantSlots(t *testing.T, spans ...string) []availability.Interval {
	t.Helper()
	want := make([]availability.Interval, 0, len(spans))
	for _, s := range spans {
		startText, endText, found := strings.Cut(s, "/")
		if !found {
			t.Fatalf("test bug: span %q is not \"start/end\"", s)
		}
		want = append(want, availability.Interval{Start: utc(t, startText), End: utc(t, endText)})
	}
	return want
}

func slotText(span availability.Interval) string {
	return span.Start.Format(time.RFC3339) + "/" + span.End.Format(time.RFC3339)
}

func slotsText(spans []availability.Interval) string {
	parts := make([]string, len(spans))
	for i, span := range spans {
		parts[i] = slotText(span)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// checkSlots fails unless got is exactly want, in order, with every time in UTC.
func checkSlots(t *testing.T, got, want []availability.Interval) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d slots %s, want %d %s", len(got), slotsText(got), len(want), slotsText(want))
	}
	for i := range got {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("slot %d = %s, want %s", i, slotText(got[i]), slotText(want[i]))
		}
		if got[i].Start.Location() != time.UTC || got[i].End.Location() != time.UTC {
			t.Errorf("slot %d = %s is not in UTC", i, slotText(got[i]))
		}
		if i > 0 && got[i].Start.Before(got[i-1].Start) {
			t.Errorf("slot %d = %s is out of order", i, slotText(got[i]))
		}
	}
}

// freeMonday runs the fixture over the whole of Monday 2026-11-02 UTC with a
// 50 minute length on a 60 minute step.
func freeMonday(t *testing.T, f *fixture) []availability.Interval {
	t.Helper()
	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, time.UTC,
		mondayUTC, mondayUTC.AddDate(0, 0, 1), 50*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}
	return got
}

func TestNewRefusesMissingDependencies(t *testing.T) {
	store := schedsvc.NewMemoryStore()
	if _, err := slots.New(nil, store); !errors.Is(err, slots.ErrMissingDependency) {
		t.Fatalf("New(nil, store) = %v, want ErrMissingDependency", err)
	} else if !strings.Contains(err.Error(), "hours") {
		t.Errorf("error %q does not name hours", err)
	}

	if _, err := slots.New(&fakeHours{}, nil); !errors.Is(err, slots.ErrMissingDependency) {
		t.Fatalf("New(hours, nil) = %v, want ErrMissingDependency", err)
	} else if !strings.Contains(err.Error(), "booked") {
		t.Errorf("error %q does not name booked", err)
	}

	f, err := slots.New(&fakeHours{}, store)
	if err != nil {
		t.Fatalf("New(hours, store): %v", err)
	}
	if f == nil {
		t.Fatal("New(hours, store) returned a nil Finder")
	}
}

func TestFreeRefusesInvalidInputBeforeReadingAnything(t *testing.T) {
	from := mondayUTC
	to := from.AddDate(0, 0, 1)
	loc := time.UTC

	cases := []struct {
		name         string
		loc          *time.Location
		from, to     time.Time
		length       time.Duration
		step         time.Duration
		wantFieldEnd string
	}{
		{"nil loc", nil, from, to, 50 * time.Minute, time.Hour, "loc"},
		{"to equals from", loc, from, from, 50 * time.Minute, time.Hour, "to"},
		{"to before from", loc, from, from.Add(-time.Hour), 50 * time.Minute, time.Hour, "to"},
		{"zero length", loc, from, to, 0, time.Hour, "length"},
		{"negative length", loc, from, to, -time.Minute, time.Hour, "length"},
		{"zero step", loc, from, to, 50 * time.Minute, 0, "step"},
		{"negative step", loc, from, to, 50 * time.Minute, -time.Minute, "step"},
		{"step 7 minutes does not divide 24 hours", loc, from, to, 50 * time.Minute, 7 * time.Minute, "step"},
		{"step 25 hours is longer than 24 hours", loc, from, to, 50 * time.Minute, 25 * time.Hour, "step"},
		{"length over MaxLength", loc, from, to, scheduling.MaxLength + time.Minute, time.Hour, "length"},
		{"range over 31 days", loc, from, from.Add(31*24*time.Hour + time.Second), 50 * time.Minute, time.Hour, "range"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
			got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, tc.loc,
				tc.from, tc.to, tc.length, tc.step)
			if !errors.Is(err, slots.ErrInvalid) {
				t.Fatalf("Free = %v, want ErrInvalid", err)
			}
			if !strings.HasSuffix(err.Error(), tc.wantFieldEnd) {
				t.Errorf("error %q does not end with the field %q", err, tc.wantFieldEnd)
			}
			if got != nil {
				t.Errorf("Free returned %d slots with a refused input", len(got))
			}
			if n := f.calls(); n != 0 {
				t.Errorf("refused input read %d sources, want 0 (rules %d, exceptions %d, booked %d)",
					n, f.hours.rulesCalls, f.hours.excCalls, f.booked.calls)
			}
		})
	}

	t.Run("exactly 31 days is accepted", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, loc,
			from, from.Add(31*24*time.Hour), 50*time.Minute, time.Hour)
		if err != nil {
			t.Fatalf("Free over exactly 31 days: %v", err)
		}
		// The range runs from Monday 2026-11-02 to Thursday 2026-12-03, so five
		// Mondays fall inside it and each gives three slots.
		if len(got) != 15 {
			t.Fatalf("Free over exactly 31 days returned %d slots, want 15", len(got))
		}
	})

	t.Run("MaxLength length is accepted", func(t *testing.T) {
		allDay := availability.WeeklyRule{Weekday: time.Monday, Start: "00:00", End: "12:00"}
		f := newFixture(t, []availability.WeeklyRule{allDay}, nil)
		got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, loc,
			from, to, scheduling.MaxLength, time.Hour)
		if err != nil {
			t.Fatalf("Free with length MaxLength: %v", err)
		}
		checkSlots(t, got, wantSlots(t,
			"2026-11-02T00:00:00Z/2026-11-02T08:00:00Z",
			"2026-11-02T01:00:00Z/2026-11-02T09:00:00Z",
			"2026-11-02T02:00:00Z/2026-11-02T10:00:00Z",
			"2026-11-02T03:00:00Z/2026-11-02T11:00:00Z",
			"2026-11-02T04:00:00Z/2026-11-02T12:00:00Z",
		))
	})
}

func TestFreeMondayMorningGivesSteppedSlots(t *testing.T) {
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
	got := freeMonday(t, f)

	// 09:00-12:00 open with nothing booked: 50 minute slots on the 60 minute
	// clock grid anchored at local midnight.
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
	if f.hours.rulesCalls != 1 || f.hours.excCalls != 1 || f.booked.calls != 1 {
		t.Errorf("reads = rules %d exceptions %d booked %d, want 1 1 1",
			f.hours.rulesCalls, f.hours.excCalls, f.booked.calls)
	}
	if f.hours.seenTenant != f.tenantID || f.hours.seenClinic != f.clinicianID {
		t.Error("a source was not given the tenant and clinician ids it was called with")
	}
	wantTo := mondayUTC.AddDate(0, 0, 1)
	if !f.hours.seenFrom.Equal(mondayUTC) || !f.hours.seenTo.Equal(wantTo) {
		t.Errorf("Hours.Exceptions range = %s..%s, want %s..%s",
			f.hours.seenFrom.Format(time.RFC3339), f.hours.seenTo.Format(time.RFC3339),
			mondayUTC.Format(time.RFC3339), wantTo.Format(time.RFC3339))
	}
	if !f.booked.seenFrm.Equal(mondayUTC) || !f.booked.seenTo.Equal(wantTo) {
		t.Errorf("Booked range = %s..%s, want %s..%s",
			f.booked.seenFrm.Format(time.RFC3339), f.booked.seenTo.Format(time.RFC3339),
			mondayUTC.Format(time.RFC3339), wantTo.Format(time.RFC3339))
	}
}

func TestFreeThirtyMinuteStepStartsOnClockGrid(t *testing.T) {
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, time.UTC,
		mondayUTC, mondayUTC.AddDate(0, 0, 1), 50*time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T09:30:00Z/2026-11-02T10:20:00Z",
		"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
		"2026-11-02T10:30:00Z/2026-11-02T11:20:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
}

func TestFreeSpanStartingOffTheClockGrid(t *testing.T) {
	rule := availability.WeeklyRule{Weekday: time.Monday, Start: "09:10", End: "12:00"}
	f := newFixture(t, []availability.WeeklyRule{rule}, nil)
	got := freeMonday(t, f)
	// The span starts at 09:10, so the 09:00 grid time is before it and the
	// first slot on the 60 minute clock grid is 10:00.
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
}

func TestFreeBookedAppointmentRemovesItsSlot(t *testing.T) {
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
	f.book(t, "confirmed 10:00", "2026-11-02T10:00:00Z", 50*time.Minute, scheduling.Confirmed)
	got := freeMonday(t, f)

	// The 10:00 slot is gone: 09:00-10:00 and 10:50-12:00 are the free spans
	// left, and the clock grid anchored at local midnight gives 09:00 and 11:00.
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
}

func TestFreeBlockingStatusesRemoveTheirSlot(t *testing.T) {
	for _, tc := range []struct {
		status scheduling.Status
		name   string
	}{
		{scheduling.Booked, "booked"},
		{scheduling.Confirmed, "confirmed"},
		{scheduling.Attended, "attended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
			f.book(t, tc.name, "2026-11-02T10:00:00Z", 50*time.Minute, tc.status)
			got := freeMonday(t, f)
			checkSlots(t, got, wantSlots(t,
				"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
				"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
			))
		})
	}
}

func TestFreeNoShowRemovesItsSlot(t *testing.T) {
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
	f.book(t, "no_show", "2026-11-02T10:00:00Z", 50*time.Minute, scheduling.NoShow)
	got := freeMonday(t, f)
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
}

func TestFreeCancelledStatusesKeepTheirSlot(t *testing.T) {
	for _, status := range []scheduling.Status{scheduling.Cancelled, scheduling.LateCancelled} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
			f.book(t, "cancelled", "2026-11-02T10:00:00Z", 50*time.Minute, status)
			got := freeMonday(t, f)
			checkSlots(t, got, wantSlots(t,
				"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
				"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
				"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
			))
		})
	}
}

func TestFreeOffExceptionRemovesItsSlot(t *testing.T) {
	off := availability.Exception{
		Start: utc(t, "2026-11-02T11:00:00Z"),
		End:   utc(t, "2026-11-02T12:00:00Z"),
		Kind:  availability.Off,
	}
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, []availability.Exception{off})
	got := freeMonday(t, f)
	checkSlots(t, got, wantSlots(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
	))
}

func TestFreeExtraExceptionOnSundayAddsSlots(t *testing.T) {
	sunday := mondayUTC.AddDate(0, 0, -1)
	extra := availability.Exception{
		Start: utc(t, "2026-11-01T09:00:00Z"),
		End:   utc(t, "2026-11-01T12:00:00Z"),
		Kind:  availability.Extra,
	}
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, []availability.Exception{extra})

	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, time.UTC,
		sunday, sunday.AddDate(0, 0, 2), 50*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}
	checkSlots(t, got, wantSlots(t,
		"2026-11-01T09:00:00Z/2026-11-01T09:50:00Z",
		"2026-11-01T10:00:00Z/2026-11-01T10:50:00Z",
		"2026-11-01T11:00:00Z/2026-11-01T11:50:00Z",
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T10:00:00Z/2026-11-02T10:50:00Z",
		"2026-11-02T11:00:00Z/2026-11-02T11:50:00Z",
	))
}

// TestFreeAcrossDaylightSavingKeepsLocalNine is the load-bearing time test: the
// clinic is in America/Denver, which leaves daylight-saving time on 1 November
// 2026. The Monday rule opens at 09:00 on the clinic's clock on both Mondays, so
// the UTC instant moves by an hour while the local clock time does not.
func TestFreeAcrossDaylightSavingKeepsLocalNine(t *testing.T) {
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Fatalf("no America/Denver zone on this machine: %v. These tests need a time zone database: install the system zone data, or build the tests with the standard library package time/tzdata imported.", err)
	}
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)

	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, loc,
		utc(t, "2026-10-26T00:00:00Z"), utc(t, "2026-11-03T00:00:00Z"), 50*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}

	// Each entry is a slot's UTC start and its clinic clock stamp: 09:00, 10:00
	// and 11:00 on the clinic clock on both Mondays, an hour apart in UTC on the
	// MDT side and an hour later in UTC on the MST side.
	want := []struct{ utcStart, clinicStart string }{
		{"2026-10-26T15:00:00Z", "2026-10-26T09:00:00"}, // MDT, UTC-6
		{"2026-10-26T16:00:00Z", "2026-10-26T10:00:00"},
		{"2026-10-26T17:00:00Z", "2026-10-26T11:00:00"},
		{"2026-11-02T16:00:00Z", "2026-11-02T09:00:00"}, // MST, UTC-7, after 2026-11-01
		{"2026-11-02T17:00:00Z", "2026-11-02T10:00:00"},
		{"2026-11-02T18:00:00Z", "2026-11-02T11:00:00"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d slots %s, want %d", len(got), slotsText(got), len(want))
	}
	for i, s := range got {
		if !s.Start.Equal(utc(t, want[i].utcStart)) {
			t.Errorf("slot %d: Start = %s, want %s", i, slotText(s), want[i].utcStart)
		}
		if s.Start.Location() != time.UTC || s.End.Location() != time.UTC {
			t.Errorf("slot %d: %s is not in UTC", i, slotText(s))
		}
		wantEnd := s.Start.Add(50 * time.Minute)
		if !s.End.Equal(wantEnd) {
			t.Errorf("slot %d: End = %s, want %s", i, slotText(s), wantEnd.Format(time.RFC3339))
		}
		gotClinic := s.Start.In(loc).Format("2006-01-02T15:04:05")
		if gotClinic != want[i].clinicStart {
			t.Errorf("slot %d: clinic clock = %s, want %s", i, gotClinic, want[i].clinicStart)
		}
	}

	_, offsetFirst := got[0].Start.In(loc).Zone()
	if offsetFirst != -6*60*60 {
		t.Errorf("offset of the first slot = %d seconds, want %d (MDT)", offsetFirst, -6*60*60)
	}
	_, offsetLast := got[len(got)-1].Start.In(loc).Zone()
	if offsetLast != -7*60*60 {
		t.Errorf("offset of the last slot = %d seconds, want %d (MST)", offsetLast, -7*60*60)
	}
}

func TestFreeSpringForwardSkipsMissingHour(t *testing.T) {
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Fatalf("no America/Denver zone on this machine: %v. These tests need a time zone database: install the system zone data, or build the tests with the standard library package time/tzdata imported.", err)
	}
	rule := availability.WeeklyRule{Weekday: time.Sunday, Start: "00:00", End: "06:00"}
	f := newFixture(t, []availability.WeeklyRule{rule}, nil)

	from := time.Date(2027, time.March, 14, 0, 0, 0, 0, loc)
	to := time.Date(2027, time.March, 15, 0, 0, 0, 0, loc)
	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, loc,
		from, to, 30*time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}

	checkSlots(t, got, wantSlots(t,
		"2027-03-14T07:00:00Z/2027-03-14T07:30:00Z",
		"2027-03-14T07:30:00Z/2027-03-14T08:00:00Z",
		"2027-03-14T08:00:00Z/2027-03-14T08:30:00Z",
		"2027-03-14T08:30:00Z/2027-03-14T09:00:00Z",
		"2027-03-14T09:00:00Z/2027-03-14T09:30:00Z",
		"2027-03-14T09:30:00Z/2027-03-14T10:00:00Z",
		"2027-03-14T10:00:00Z/2027-03-14T10:30:00Z",
		"2027-03-14T10:30:00Z/2027-03-14T11:00:00Z",
		"2027-03-14T11:00:00Z/2027-03-14T11:30:00Z",
		"2027-03-14T11:30:00Z/2027-03-14T12:00:00Z",
	))

	wantLocal := []string{"00:00", "00:30", "01:00", "01:30", "03:00", "03:30", "04:00", "04:30", "05:00", "05:30"}
	if len(got) != len(wantLocal) {
		t.Fatalf("got %d slots %s, want %d", len(got), slotsText(got), len(wantLocal))
	}
	seen := make(map[time.Time]bool, len(got))
	for i, s := range got {
		if seen[s.Start] {
			t.Errorf("slot %d repeats start %s", i, s.Start.Format(time.RFC3339))
		}
		seen[s.Start] = true
		local := s.Start.In(loc).Format("15:04")
		if local != wantLocal[i] {
			t.Errorf("slot %d local clock = %s, want %s", i, local, wantLocal[i])
		}
		if local == "02:00" || local == "02:30" {
			t.Errorf("slot %d starts at the missing local clock %s", i, local)
		}
	}
}

func TestFreeFallBackRepeatedHourHasNoDuplicateStarts(t *testing.T) {
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Fatalf("no America/Denver zone on this machine: %v. These tests need a time zone database: install the system zone data, or build the tests with the standard library package time/tzdata imported.", err)
	}
	rule := availability.WeeklyRule{Weekday: time.Sunday, Start: "00:00", End: "06:00"}
	f := newFixture(t, []availability.WeeklyRule{rule}, nil)

	from := time.Date(2027, time.November, 7, 0, 0, 0, 0, loc)
	to := time.Date(2027, time.November, 8, 0, 0, 0, 0, loc)
	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, loc,
		from, to, 30*time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatalf("Free: %v", err)
	}

	wantLocal := []string{"00:00", "00:30", "01:00", "01:30", "02:00", "02:30", "03:00", "03:30", "04:00", "04:30", "05:00", "05:30"}
	if len(got) != len(wantLocal) {
		t.Fatalf("got %d slots %s, want %d", len(got), slotsText(got), len(wantLocal))
	}
	seen := make(map[time.Time]bool, len(got))
	for i, s := range got {
		if i > 0 && !s.Start.After(got[i-1].Start) {
			t.Errorf("slot %d start %s is not strictly after slot %d start %s",
				i, s.Start.Format(time.RFC3339), i-1, got[i-1].Start.Format(time.RFC3339))
		}
		if seen[s.Start] {
			t.Errorf("slot %d repeats start %s", i, s.Start.Format(time.RFC3339))
		}
		seen[s.Start] = true
		local := s.Start.In(loc).Format("15:04")
		if local != wantLocal[i] {
			t.Errorf("slot %d local clock = %s, want %s", i, local, wantLocal[i])
		}
	}
}

func TestFreeSourceErrorsCarryNoIDs(t *testing.T) {
	rulesErr := errors.New("SYNTH opening-hours source failed")
	excErr := errors.New("SYNTH exception source failed")
	bookedErr := errors.New("SYNTH appointment source failed")

	t.Run("rules", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		f.hours.rulesErr = rulesErr
		checkSourceError(t, f, rulesErr, "read opening hours")
	})
	t.Run("exceptions", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		f.hours.excErr = excErr
		checkSourceError(t, f, excErr, "read opening-hour exceptions")
	})
	t.Run("booked", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		f.book(t, "blocked", "2026-11-02T10:00:00Z", 50*time.Minute, scheduling.Confirmed)
		f.booked.err = bookedErr
		checkSourceError(t, f, bookedErr, "read booked appointments")
	})
}

func checkSourceError(t *testing.T, f *fixture, source error, operation string) {
	t.Helper()
	got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, time.UTC,
		mondayUTC, mondayUTC.AddDate(0, 0, 1), 50*time.Minute, time.Hour)
	if err == nil {
		t.Fatalf("Free returned %d slots and nil, want the source error %v", len(got), source)
	}
	if got != nil {
		t.Errorf("Free returned %d slots alongside an error", len(got))
	}
	if !errors.Is(err, source) {
		t.Errorf("error = %v, want it to wrap the source error %v", err, source)
	}
	if !strings.Contains(err.Error(), operation) {
		t.Errorf("error %q does not name the operation %q", err, operation)
	}
	if strings.Contains(err.Error(), "SYNTH Client") {
		t.Errorf("error %q holds client data", err)
	}
	for _, id := range []string{f.tenantID, f.clinicianID, synthID(t, "SYNTH Appt blocked")} {
		if strings.Contains(err.Error(), id) {
			t.Errorf("error %q carries the id %s", err, id)
		}
	}
}

func TestFreeReturnsOnlyIntervals(t *testing.T) {
	f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
	f.book(t, "confirmed 10:00", "2026-11-02T10:00:00Z", 50*time.Minute, scheduling.Confirmed)

	// The assignment below is a privacy check at compile time: Free hands back
	// []availability.Interval and nothing else, so a result has no field that
	// could hold a client reference.
	var got []availability.Interval = freeMonday(t, f)
	if len(got) == 0 {
		t.Fatal("no slots to inspect")
	}
	gotType := reflect.TypeOf(got)
	wantType := reflect.TypeOf([]availability.Interval{})
	if gotType != wantType {
		t.Errorf("Free returns %s, want %s", gotType, wantType)
	}
	interval := reflect.TypeOf(availability.Interval{})
	for _, name := range []string{"ClientRef", "ID", "Name", "Status", "Ref"} {
		if _, found := interval.FieldByName(name); found {
			t.Errorf("availability.Interval carries a %s field, which is PHI", name)
		}
	}
}

func TestFreeNothingFreeIsEmptySliceNotNil(t *testing.T) {
	t.Run("no rules at all", func(t *testing.T) {
		f := newFixture(t, nil, nil)
		got := freeMonday(t, f)
		if got == nil {
			t.Fatal("Free returned a nil slice, want an empty one")
		}
		if len(got) != 0 {
			t.Fatalf("Free with no rules returned %d slots, want 0", len(got))
		}
	})

	t.Run("every open minute is booked", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		f.book(t, "all morning", "2026-11-02T09:00:00Z", 3*time.Hour, scheduling.Attended)
		got := freeMonday(t, f)
		if got == nil {
			t.Fatal("Free returned a nil slice when everything was booked, want an empty one")
		}
		if len(got) != 0 {
			t.Fatalf("Free returned %d slots when every free minute was booked, want 0: %s", len(got), slotsText(got))
		}
	})

	t.Run("the slot does not fit the open time", func(t *testing.T) {
		f := newFixture(t, []availability.WeeklyRule{mondayRule}, nil)
		got, err := f.finder.Free(context.Background(), f.tenantID, f.clinicianID, time.UTC,
			mondayUTC, mondayUTC.AddDate(0, 0, 1), 4*time.Hour, time.Hour)
		if err != nil {
			t.Fatalf("Free: %v", err)
		}
		if got == nil {
			t.Fatal("Free returned a nil slice, want an empty one")
		}
		if len(got) != 0 {
			t.Fatalf("Free returned %d slots that do not fit 3 hours of open time, want 0", len(got))
		}
	})
}
