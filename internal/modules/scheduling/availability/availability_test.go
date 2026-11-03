package availability

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// clinicZone is the clinic's zone for every test: it holds the United States
// daylight-saving change of 1 November 2026, when the clock goes from CDT
// (UTC-5) to CST (UTC-6).
const clinicZone = "America/Chicago"

// clinic loads the clinic zone. A machine with no time zone database fails
// here with a clear message instead of skipping silently, because every
// daylight-saving assertion below is meaningless without that zone.
func clinic(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(clinicZone)
	if err != nil {
		t.Fatalf("no %q zone on this machine: time.LoadLocation(%q) failed: %v. These tests need a time zone database: install the system zone data, or build the tests with the standard library package time/tzdata imported.",
			clinicZone, clinicZone, err)
	}
	return loc
}

// weekdays is a Mon to Fri clinic week.
func weekdays(start, end string) []WeeklyRule {
	return []WeeklyRule{
		{Weekday: time.Monday, Start: start, End: end},
		{Weekday: time.Tuesday, Start: start, End: end},
		{Weekday: time.Wednesday, Start: start, End: end},
		{Weekday: time.Thursday, Start: start, End: end},
		{Weekday: time.Friday, Start: start, End: end},
	}
}

// utc parses an RFC 3339 UTC stamp such as "2026-11-02T15:00:00Z".
func utc(t *testing.T, stamp string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("test bug: cannot read UTC time %q: %v", stamp, err)
	}
	return v.UTC()
}

// wantSpans turns "start/end" RFC 3339 UTC stamps into intervals.
func wantSpans(t *testing.T, spans ...string) []Interval {
	t.Helper()
	want := make([]Interval, 0, len(spans))
	for _, s := range spans {
		startText, endText, found := strings.Cut(s, "/")
		if !found {
			t.Fatalf("test bug: span %q is not \"start/end\"", s)
		}
		want = append(want, Interval{Start: utc(t, startText), End: utc(t, endText)})
	}
	return want
}

func spanText(span Interval) string {
	return span.Start.Format(time.RFC3339) + "/" + span.End.Format(time.RFC3339)
}

func spansText(spans []Interval) string {
	parts := make([]string, len(spans))
	for i, span := range spans {
		parts[i] = spanText(span)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// checkSpans fails unless got is exactly want, in order, with every time in
// UTC.
func checkSpans(t *testing.T, got, want []Interval) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d intervals %s, want %d %s", len(got), spansText(got), len(want), spansText(want))
	}
	for i := range got {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("interval %d = %s, want %s", i, spanText(got[i]), spanText(want[i]))
		}
		if got[i].Start.Location() != time.UTC || got[i].End.Location() != time.UTC {
			t.Errorf("interval %d = %s is not in UTC", i, spanText(got[i]))
		}
	}
}

// TestOpenWeekAcrossDaylightSavingKeepsLocalClock is the load-bearing test of
// this package: a Mon to Fri 09:00-17:00 week in America/Chicago spanning the
// daylight-saving change of 1 November 2026. Before the change the clinic is
// on CDT (UTC-5), so 09:00 is 14:00Z; after it the clinic is on CST (UTC-6),
// so 09:00 is 15:00Z. The local clock time must not move even though the UTC
// instant does.
func TestOpenWeekAcrossDaylightSavingKeepsLocalClock(t *testing.T) {
	loc := clinic(t)

	// The premise: the offsets really do differ on these two days.
	if _, off := time.Date(2026, 10, 30, 9, 0, 0, 0, loc).Zone(); off != -5*3600 {
		t.Fatalf("premise broken: 2026-10-30 09:00 %s offset = %d, want %d (CDT)", clinicZone, off, -5*3600)
	}
	if _, off := time.Date(2026, 11, 2, 9, 0, 0, 0, loc).Zone(); off != -6*3600 {
		t.Fatalf("premise broken: 2026-11-02 09:00 %s offset = %d, want %d (CST)", clinicZone, off, -6*3600)
	}

	got, err := Open(loc, weekdays("09:00", "17:00"), nil,
		time.Date(2026, 10, 26, 0, 0, 0, 0, loc),
		time.Date(2026, 11, 3, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSpans(t, got, wantSpans(t,
		"2026-10-26T14:00:00Z/2026-10-26T22:00:00Z",
		"2026-10-27T14:00:00Z/2026-10-27T22:00:00Z",
		"2026-10-28T14:00:00Z/2026-10-28T22:00:00Z",
		"2026-10-29T14:00:00Z/2026-10-29T22:00:00Z",
		"2026-10-30T14:00:00Z/2026-10-30T22:00:00Z",
		"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z",
	))
	if len(got) != 6 {
		t.Fatalf("got %d intervals, want 6, so the checks below cannot run", len(got))
	}
	if local := got[0].Start.In(loc); local.Format("2006-01-02 15:04") != "2026-10-26 09:00" {
		t.Errorf("first open time is %s in %s, want 2026-10-26 09:00", local.Format(time.RFC3339), clinicZone)
	}
	if local := got[len(got)-1].Start.In(loc); local.Format("2006-01-02 15:04") != "2026-11-02 09:00" {
		t.Errorf("last open time is %s in %s, want 2026-11-02 09:00", local.Format(time.RFC3339), clinicZone)
	}
}

// mondayInZone is Monday 2 November 2026, on CST (UTC-6): 09:00 local is
// 15:00Z.
func mondayInZone(t *testing.T, loc *time.Location) (time.Time, time.Time) {
	t.Helper()
	return time.Date(2026, 11, 2, 0, 0, 0, 0, loc), time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
}

func TestOpenOffInsideRule(t *testing.T) {
	loc := clinic(t)
	from, to := mondayInZone(t, loc)
	exceptions := []Exception{{
		Start: time.Date(2026, 11, 2, 12, 0, 0, 0, loc),
		End:   time.Date(2026, 11, 2, 13, 0, 0, 0, loc),
		Kind:  Off,
	}}
	got, err := Open(loc, []WeeklyRule{{Weekday: time.Monday, Start: "09:00", End: "17:00"}}, exceptions, from, to)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSpans(t, got, wantSpans(t,
		"2026-11-02T15:00:00Z/2026-11-02T18:00:00Z",
		"2026-11-02T19:00:00Z/2026-11-02T23:00:00Z",
	))
}

func TestOpenOffAcrossRuleEdges(t *testing.T) {
	loc := clinic(t)
	from, to := mondayInZone(t, loc)
	rules := []WeeklyRule{{Weekday: time.Monday, Start: "09:00", End: "17:00"}}

	tests := []struct {
		name string
		off  string
		want []string
	}{
		{
			name: "off runs into the start of the rule",
			off:  "08:00-10:00",
			want: []string{"2026-11-02T16:00:00Z/2026-11-02T23:00:00Z"},
		},
		{
			name: "off runs past the end of the rule",
			off:  "16:00-19:00",
			want: []string{"2026-11-02T15:00:00Z/2026-11-02T22:00:00Z"},
		},
		{
			name: "off touches the start of the rule only",
			off:  "07:00-09:00",
			want: []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
		},
		{
			name: "off touches the end of the rule only",
			off:  "17:00-18:00",
			want: []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
		},
	}
	for _, tc := range tests {
		startClock, endClock, found := strings.Cut(tc.off, "-")
		if !found {
			t.Fatalf("test bug: off %q is not \"HH:MM-HH:MM\"", tc.off)
		}
		exceptions := []Exception{{
			Start: localClock(t, loc, 2026, time.November, 2, startClock),
			End:   localClock(t, loc, 2026, time.November, 2, endClock),
			Kind:  Off,
		}}
		got, err := Open(loc, rules, exceptions, from, to)
		if err != nil {
			t.Errorf("%s: Open: %v", tc.name, err)
			continue
		}
		checkSpans(t, got, wantSpans(t, tc.want...))
	}
}

// localClock is a clinic clock time on a given date.
func localClock(t *testing.T, loc *time.Location, year int, month time.Month, day int, clock string) time.Time {
	t.Helper()
	hourText, minuteText, found := strings.Cut(clock, ":")
	if !found {
		t.Fatalf("test bug: clock %q is not \"HH:MM\"", clock)
	}
	hour, err := strconv.Atoi(hourText)
	if err != nil {
		t.Fatalf("test bug: clock %q: %v", clock, err)
	}
	minute, err := strconv.Atoi(minuteText)
	if err != nil {
		t.Fatalf("test bug: clock %q: %v", clock, err)
	}
	return time.Date(year, month, day, hour, minute, 0, 0, loc)
}

func TestOpenOffCoveringRule(t *testing.T) {
	loc := clinic(t)
	from, to := mondayInZone(t, loc)
	rules := []WeeklyRule{{Weekday: time.Monday, Start: "09:00", End: "17:00"}}

	tests := []struct {
		name string
		off  [2]time.Time
	}{
		{
			name: "off covers the whole day",
			off: [2]time.Time{
				time.Date(2026, 11, 2, 0, 0, 0, 0, loc),
				time.Date(2026, 11, 2, 23, 59, 0, 0, loc),
			},
		},
		{
			name: "off covers the rule exactly",
			off: [2]time.Time{
				time.Date(2026, 11, 2, 9, 0, 0, 0, loc),
				time.Date(2026, 11, 2, 17, 0, 0, 0, loc),
			},
		},
		{
			name: "off covers the rule and the days around it",
			off: [2]time.Time{
				time.Date(2026, 11, 1, 12, 0, 0, 0, loc),
				time.Date(2026, 11, 3, 12, 0, 0, 0, loc),
			},
		},
	}
	for _, tc := range tests {
		exceptions := []Exception{{Start: tc.off[0], End: tc.off[1], Kind: Off}}
		got, err := Open(loc, rules, exceptions, from, to)
		if err != nil {
			t.Errorf("%s: Open: %v", tc.name, err)
			continue
		}
		if len(got) != 0 {
			t.Errorf("%s: got %s, want no open time", tc.name, spansText(got))
		}
	}
}

func TestOpenExtraOnDayWithNoRule(t *testing.T) {
	loc := clinic(t)
	// Saturday 7 November 2026: no weekly rule opens it, only the Extra.
	from := time.Date(2026, 11, 7, 0, 0, 0, 0, loc)
	to := time.Date(2026, 11, 8, 0, 0, 0, 0, loc)
	exceptions := []Exception{{
		Start: time.Date(2026, 11, 7, 10, 0, 0, 0, loc),
		End:   time.Date(2026, 11, 7, 12, 0, 0, 0, loc),
		Kind:  Extra,
	}}
	got, err := Open(loc, weekdays("09:00", "17:00"), exceptions, from, to)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSpans(t, got, wantSpans(t, "2026-11-07T16:00:00Z/2026-11-07T18:00:00Z"))
}

func TestOpenMergesTouchingAndOverlapping(t *testing.T) {
	loc := clinic(t)
	from, to := mondayInZone(t, loc)
	rules := []WeeklyRule{
		{Weekday: time.Monday, Start: "09:00", End: "12:00"},
		{Weekday: time.Monday, Start: "12:00", End: "14:00"},
		{Weekday: time.Monday, Start: "13:00", End: "15:00"},
		{Weekday: time.Monday, Start: "16:00", End: "17:00"},
	}
	exceptions := []Exception{
		// Overlaps the 16:00-17:00 rule, so the two become one span.
		{
			Start: time.Date(2026, 11, 2, 16, 30, 0, 0, loc),
			End:   time.Date(2026, 11, 2, 17, 30, 0, 0, loc),
			Kind:  Extra,
		},
		// Evening session, well clear of everything else.
		{
			Start: time.Date(2026, 11, 2, 20, 0, 0, 0, loc),
			End:   time.Date(2026, 11, 2, 21, 30, 0, 0, loc),
			Kind:  Extra,
		},
	}
	got, err := Open(loc, rules, exceptions, from, to)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSpans(t, got, wantSpans(t,
		"2026-11-02T15:00:00Z/2026-11-02T21:00:00Z",
		"2026-11-02T22:00:00Z/2026-11-02T23:30:00Z",
		"2026-11-03T02:00:00Z/2026-11-03T03:30:00Z",
	))
}

func TestOpenOffWinsOverExtra(t *testing.T) {
	loc := clinic(t)
	from := time.Date(2026, 11, 7, 0, 0, 0, 0, loc)
	to := time.Date(2026, 11, 8, 0, 0, 0, 0, loc)
	exceptions := []Exception{
		{
			Start: time.Date(2026, 11, 7, 10, 0, 0, 0, loc),
			End:   time.Date(2026, 11, 7, 14, 0, 0, 0, loc),
			Kind:  Extra,
		},
		{
			Start: time.Date(2026, 11, 7, 12, 0, 0, 0, loc),
			End:   time.Date(2026, 11, 7, 13, 0, 0, 0, loc),
			Kind:  Off,
		},
	}
	got, err := Open(loc, weekdays("09:00", "17:00"), exceptions, from, to)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSpans(t, got, wantSpans(t,
		"2026-11-07T16:00:00Z/2026-11-07T18:00:00Z",
		"2026-11-07T19:00:00Z/2026-11-07T20:00:00Z",
	))
}

func TestBusyRemovesBookedTime(t *testing.T) {
	tests := []struct {
		name   string
		open   []string
		booked []string
		want   []string
	}{
		{
			name:   "one booking splits the day",
			open:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: []string{"2026-11-02T16:00:00Z/2026-11-02T17:00:00Z"},
			want: []string{
				"2026-11-02T15:00:00Z/2026-11-02T16:00:00Z",
				"2026-11-02T17:00:00Z/2026-11-02T23:00:00Z",
			},
		},
		{
			name: "two bookings leave three gaps",
			open: []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: []string{
				"2026-11-02T16:00:00Z/2026-11-02T17:00:00Z",
				"2026-11-02T20:00:00Z/2026-11-02T21:00:00Z",
			},
			want: []string{
				"2026-11-02T15:00:00Z/2026-11-02T16:00:00Z",
				"2026-11-02T17:00:00Z/2026-11-02T20:00:00Z",
				"2026-11-02T21:00:00Z/2026-11-02T23:00:00Z",
			},
		},
		{
			name: "bookings at both ends only trim",
			open: []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: []string{
				"2026-11-02T14:00:00Z/2026-11-02T16:00:00Z",
				"2026-11-02T22:00:00Z/2026-11-03T01:00:00Z",
			},
			want: []string{"2026-11-02T16:00:00Z/2026-11-02T22:00:00Z"},
		},
		{
			name:   "bookings that only touch the edges leave the day open",
			open:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: []string{"2026-11-02T14:00:00Z/2026-11-02T15:00:00Z", "2026-11-02T23:00:00Z/2026-11-03T01:00:00Z"},
			want:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
		},
		{
			name:   "booking everything leaves nothing",
			open:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			want:   nil,
		},
		{
			name:   "touching open spans merge before booking",
			open:   []string{"2026-11-02T16:00:00Z/2026-11-02T18:00:00Z", "2026-11-02T14:00:00Z/2026-11-02T16:00:00Z"},
			booked: []string{"2026-11-02T15:30:00Z/2026-11-02T16:30:00Z"},
			want: []string{
				"2026-11-02T14:00:00Z/2026-11-02T15:30:00Z",
				"2026-11-02T16:30:00Z/2026-11-02T18:00:00Z",
			},
		},
		{
			name:   "nothing booked keeps all the open time",
			open:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
			booked: nil,
			want:   []string{"2026-11-02T15:00:00Z/2026-11-02T23:00:00Z"},
		},
		{
			name:   "nothing open is nothing to book",
			open:   nil,
			booked: []string{"2026-11-02T16:00:00Z/2026-11-02T17:00:00Z"},
			want:   nil,
		},
	}
	for _, tc := range tests {
		got := Busy(spansOf(t, tc.open), spansOf(t, tc.booked))
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %s, want %s", tc.name, spansText(got), spansText(spansOf(t, tc.want)))
			continue
		}
		checkSpans(t, got, spansOf(t, tc.want))
	}
}

func spansOf(t *testing.T, spans []string) []Interval {
	t.Helper()
	if len(spans) == 0 {
		return nil
	}
	return wantSpans(t, spans...)
}

func TestSlotsStepGrid(t *testing.T) {
	open := spansOf(t, []string{"2026-11-02T09:00:00Z/2026-11-02T10:30:00Z"})
	got := Slots(open, 50*time.Minute, 15*time.Minute)
	checkSpans(t, got, wantSpans(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T09:15:00Z/2026-11-02T10:05:00Z",
		"2026-11-02T09:30:00Z/2026-11-02T10:20:00Z",
	))
}

func TestSlotsGridAnchorsOnEachOpenSpan(t *testing.T) {
	open := spansOf(t, []string{
		"2026-11-02T09:00:00Z/2026-11-02T10:30:00Z",
		"2026-11-02T13:07:00Z/2026-11-02T14:37:00Z",
	})
	got := Slots(open, 50*time.Minute, 15*time.Minute)
	checkSpans(t, got, wantSpans(t,
		"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z",
		"2026-11-02T09:15:00Z/2026-11-02T10:05:00Z",
		"2026-11-02T09:30:00Z/2026-11-02T10:20:00Z",
		"2026-11-02T13:07:00Z/2026-11-02T13:57:00Z",
		"2026-11-02T13:22:00Z/2026-11-02T14:12:00Z",
		"2026-11-02T13:37:00Z/2026-11-02T14:27:00Z",
	))
}

func TestSlotsEdgeCases(t *testing.T) {
	tests := []struct {
		name   string
		open   []string
		length time.Duration
		step   time.Duration
		want   []string
	}{
		{
			name:   "a slot that ends exactly at the end of the open span is kept",
			open:   []string{"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z"},
			length: 50 * time.Minute,
			step:   15 * time.Minute,
			want:   []string{"2026-11-02T09:00:00Z/2026-11-02T09:50:00Z"},
		},
		{
			name:   "an open span one minute too short yields nothing",
			open:   []string{"2026-11-02T09:00:00Z/2026-11-02T09:49:00Z"},
			length: 50 * time.Minute,
			step:   15 * time.Minute,
		},
		{
			name:   "a step larger than the length still grids from the start",
			open:   []string{"2026-11-02T09:00:00Z/2026-11-02T10:30:00Z"},
			length: 20 * time.Minute,
			step:   30 * time.Minute,
			want: []string{
				"2026-11-02T09:00:00Z/2026-11-02T09:20:00Z",
				"2026-11-02T09:30:00Z/2026-11-02T09:50:00Z",
				"2026-11-02T10:00:00Z/2026-11-02T10:20:00Z",
			},
		},
		{
			name:   "no length means no slots",
			open:   []string{"2026-11-02T09:00:00Z/2026-11-02T10:30:00Z"},
			length: 0,
			step:   15 * time.Minute,
		},
		{
			name:   "no step means no slots",
			open:   []string{"2026-11-02T09:00:00Z/2026-11-02T10:30:00Z"},
			length: 50 * time.Minute,
			step:   0,
		},
		{
			name:   "no open time means no slots",
			open:   nil,
			length: 50 * time.Minute,
			step:   15 * time.Minute,
		},
	}
	for _, tc := range tests {
		got := Slots(spansOf(t, tc.open), tc.length, tc.step)
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %s, want %s", tc.name, spansText(got), spansText(spansOf(t, tc.want)))
			continue
		}
		checkSpans(t, got, spansOf(t, tc.want))
	}
}

// bookedDay is the clinic's existing bookings used by the Conflicts tests.
var bookedDay = []string{
	"2026-11-02T10:00:00Z/2026-11-02T11:00:00Z",
	"2026-11-02T11:00:00Z/2026-11-02T12:00:00Z",
	"2026-11-02T14:00:00Z/2026-11-02T15:00:00Z",
}

func TestConflictsOverlap(t *testing.T) {
	existing := spansOf(t, bookedDay)
	candidate := Interval{Start: utc(t, "2026-11-02T10:30:00Z"), End: utc(t, "2026-11-02T11:30:00Z")}
	got := Conflicts(existing, candidate)
	checkIndexes(t, got, 0, 1)
}

func TestConflictsContainment(t *testing.T) {
	existing := spansOf(t, bookedDay)
	inside := Interval{Start: utc(t, "2026-11-02T10:15:00Z"), End: utc(t, "2026-11-02T10:45:00Z")}
	checkIndexes(t, Conflicts(existing, inside), 0)

	around := Interval{Start: utc(t, "2026-11-02T09:00:00Z"), End: utc(t, "2026-11-02T16:00:00Z")}
	checkIndexes(t, Conflicts(existing, around), 0, 1, 2)
}

func TestConflictsTouchingIsNotAConflict(t *testing.T) {
	existing := spansOf(t, bookedDay)
	before := Interval{Start: utc(t, "2026-11-02T09:00:00Z"), End: utc(t, "2026-11-02T10:00:00Z")}
	checkIndexes(t, Conflicts(existing, before))

	after := Interval{Start: utc(t, "2026-11-02T15:00:00Z"), End: utc(t, "2026-11-02T16:00:00Z")}
	checkIndexes(t, Conflicts(existing, after))

	inTheGap := Interval{Start: utc(t, "2026-11-02T12:00:00Z"), End: utc(t, "2026-11-02T14:00:00Z")}
	checkIndexes(t, Conflicts(existing, inTheGap))
}

func TestConflictsIdentical(t *testing.T) {
	existing := spansOf(t, bookedDay)
	identical := Interval{Start: utc(t, "2026-11-02T11:00:00Z"), End: utc(t, "2026-11-02T12:00:00Z")}
	checkIndexes(t, Conflicts(existing, identical), 1)
}

func checkIndexes(t *testing.T, got []int, want ...int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got indexes %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got indexes %v, want %v", got, want)
		}
	}
}

func TestBadRulesNameTheirIndex(t *testing.T) {
	loc := clinic(t)
	from := time.Date(2026, 11, 2, 0, 0, 0, 0, loc)
	to := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	good := WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "17:00"}

	tests := []struct {
		name  string
		rules []WeeklyRule
		index int
	}{
		{"hour not zero padded", []WeeklyRule{{Weekday: time.Monday, Start: "9:00", End: "17:00"}}, 0},
		{"hour 24", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "09:00", End: "24:00"}}, 1},
		{"minute 60", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "09:00", End: "17:60"}}, 1},
		{"empty start", []WeeklyRule{good, good, {Weekday: time.Tuesday, Start: "", End: "17:00"}}, 2},
		{"dash for colon", []WeeklyRule{good, good, good, {Weekday: time.Tuesday, Start: "09-00", End: "17:00"}}, 3},
		{"no separator", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "0900", End: "17:00"}}, 1},
		{"space padded hour", []WeeklyRule{good, {Weekday: time.Tuesday, Start: " 9:00", End: "17:00"}}, 1},
		{"signed hour", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "-9:00", End: "17:00"}}, 1},
		{"seconds appended", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "09:00", End: "17:00:00"}}, 1},
		{"end equals start", []WeeklyRule{good, {Weekday: time.Tuesday, Start: "17:00", End: "17:00"}}, 1},
		{"end before start", []WeeklyRule{{Weekday: time.Monday, Start: "17:00", End: "09:00"}}, 0},
		{"end wraps past midnight", []WeeklyRule{good, good, {Weekday: time.Tuesday, Start: "20:00", End: "02:00"}}, 2},
	}
	ruleIndex := regexp.MustCompile(`rule (\d+)`)
	for _, tc := range tests {
		_, err := Open(loc, tc.rules, nil, from, to)
		if err == nil {
			t.Errorf("%s: Open accepted the rule list, want an error", tc.name)
			continue
		}
		match := ruleIndex.FindStringSubmatch(err.Error())
		if match == nil {
			t.Errorf("%s: error %q names no rule index", tc.name, err)
			continue
		}
		if got := match[1]; got != strconv.Itoa(tc.index) {
			t.Errorf("%s: error %q names rule %s, want rule %d", tc.name, err, got, tc.index)
		}
	}
}

func TestOpenRejectsNilLocation(t *testing.T) {
	if _, err := Open(nil, weekdays("09:00", "17:00"), nil, utc(t, "2026-11-02T00:00:00Z"), utc(t, "2026-11-03T00:00:00Z")); err == nil {
		t.Error("Open accepted a nil location, want an error")
	}
}

func TestOpenRejectsUnknownExceptionKind(t *testing.T) {
	loc := clinic(t)
	from := time.Date(2026, 11, 2, 0, 0, 0, 0, loc)
	to := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	exceptions := []Exception{
		{
			Start: time.Date(2026, 11, 2, 12, 0, 0, 0, loc),
			End:   time.Date(2026, 11, 2, 13, 0, 0, 0, loc),
			Kind:  Off,
		},
		{
			Start: time.Date(2026, 11, 2, 14, 0, 0, 0, loc),
			End:   time.Date(2026, 11, 2, 15, 0, 0, 0, loc),
			Kind:  ExceptionKind(42),
		},
	}
	_, err := Open(loc, weekdays("09:00", "17:00"), exceptions, from, to)
	if err == nil {
		t.Fatal("Open accepted an unknown exception kind, want an error")
	}
	match := regexp.MustCompile(`exception (\d+)`).FindStringSubmatch(err.Error())
	if match == nil || match[1] != "1" {
		t.Errorf("error %q should name exception 1", err)
	}
}

func TestOpenEmptyRangeHasNoIntervals(t *testing.T) {
	loc := clinic(t)
	noon := time.Date(2026, 11, 2, 12, 0, 0, 0, loc)
	for _, tc := range []struct {
		name string
		from time.Time
		to   time.Time
	}{
		{"from equals to", noon, noon},
		{"from after to", noon.Add(time.Hour), noon},
	} {
		got, err := Open(loc, weekdays("09:00", "17:00"), nil, tc.from, tc.to)
		if err != nil {
			t.Errorf("%s: Open: %v", tc.name, err)
			continue
		}
		if len(got) != 0 {
			t.Errorf("%s: got %s, want no open time", tc.name, spansText(got))
		}
	}
}
