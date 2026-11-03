package recurrence

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const chicago = "America/Chicago"

func mustChicago(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(chicago)
	if err != nil {
		t.Fatalf("load location %s: %v (no tzdata available to the test binary)", chicago, err)
	}
	return loc
}

// mustUTC parses an RFC 3339 instant in UTC.
func mustUTC(t *testing.T, stamp string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("parse %q: %v", stamp, err)
	}
	return v.UTC()
}

func wantFieldError(t *testing.T, err error, want error, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error naming %s, got nil", field)
	}
	if !errors.Is(err, want) {
		t.Errorf("error = %v, want %v", err, want)
	}
	if !strings.Contains(err.Error(), field) {
		t.Errorf("error %q does not name the field %s", err, field)
	}
}

func TestWeeklyCountTenKeepsLocalWallClockAcrossDST(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	got, err := Expand(loc, first, 45*time.Minute, Rule{Every: 1, Count: 10})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("got %d occurrences, want 10", len(got))
	}

	wantUTC := []string{
		"2026-10-26T20:00:00Z", // CDT, UTC-5
		"2026-11-02T21:00:00Z", // CST after 2026-11-01, UTC-6
		"2026-11-09T21:00:00Z",
		"2026-11-16T21:00:00Z",
		"2026-11-23T21:00:00Z",
		"2026-11-30T21:00:00Z",
		"2026-12-07T21:00:00Z",
		"2026-12-14T21:00:00Z",
		"2026-12-21T21:00:00Z",
		"2026-12-28T21:00:00Z",
	}
	for i, o := range got {
		if o.Index != i {
			t.Errorf("occurrence %d: Index = %d, want %d", i, o.Index, i)
		}
		if want := mustUTC(t, wantUTC[i]); !o.Start.Equal(want) {
			t.Errorf("occurrence %d: Start = %s, want %s", i, o.Start.Format(time.RFC3339), want)
		}
		if o.Start.Location() != time.UTC {
			t.Errorf("occurrence %d: Start is not in UTC", i)
		}
		if want := o.Start.Add(45 * time.Minute); !o.End.Equal(want) {
			t.Errorf("occurrence %d: End = %s, want %s", i, o.End.Format(time.RFC3339), want.Format(time.RFC3339))
		}
		if h, m, _ := o.Start.In(loc).Clock(); h != 15 || m != 0 {
			t.Errorf("occurrence %d: local start = %02d:%02d, want 15:00", i, h, m)
		}
		if want := first.AddDate(0, 0, 7*i); !o.Start.In(loc).Equal(want) {
			t.Errorf("occurrence %d: local start = %s, want %s", i, o.Start.In(loc), want)
		}
	}

	if _, offsetFirst := got[0].Start.In(loc).Zone(); offsetFirst != -5*60*60 {
		t.Errorf("offset of the first occurrence = %d seconds, want %d", offsetFirst, -5*60*60)
	}
	if _, offsetSecond := got[1].Start.In(loc).Zone(); offsetSecond != -6*60*60 {
		t.Errorf("offset after 2026-11-01 = %d seconds, want %d", offsetSecond, -6*60*60)
	}
}

func TestEveryTwoWeeksWithUntilIsInclusiveOfEndDate(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	// Occurrences fall on 2026-10-26, 11-09, 11-23, 12-07 and 12-21. Until is
	// set to 09:00 local on the last of those dates, earlier in the day than
	// the occurrence itself, to prove the whole end date is included.
	until := time.Date(2026, 12, 21, 9, 0, 0, 0, loc)
	got, err := Expand(loc, first, time.Hour, Rule{Every: 2, Until: until})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d occurrences, want 5", len(got))
	}
	last := got[len(got)-1]
	if last.Index != 4 {
		t.Errorf("last Index = %d, want 4", last.Index)
	}
	if want := mustUTC(t, "2026-12-21T21:00:00Z"); !last.Start.Equal(want) {
		t.Errorf("last Start = %s, want %s", last.Start.Format(time.RFC3339), want)
	}
	if want := first.AddDate(0, 0, 14*4); !last.Start.In(loc).Equal(want) {
		t.Errorf("last Start local = %s, want %s", last.Start.In(loc), want)
	}

	// One day earlier than an occurrence date drops that occurrence.
	short, err := Expand(loc, first, time.Hour, Rule{Every: 2, Until: first.AddDate(0, 0, 14*4-1)})
	if err != nil {
		t.Fatalf("Expand with the earlier Until: %v", err)
	}
	if len(short) != 4 {
		t.Fatalf("got %d occurrences with Until one day earlier, want 4", len(short))
	}

	// Until before the first occurrence bounds the series to nothing.
	empty, err := Expand(loc, first, time.Hour, Rule{Every: 2, Until: first.AddDate(0, 0, -1)})
	if err != nil {
		t.Fatalf("Expand with Until before firstStart: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("got %d occurrences with Until before firstStart, want 0", len(empty))
	}
}

func TestCount52AcceptedAnd53Refused(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	got, err := Expand(loc, first, 30*time.Minute, Rule{Every: 1, Count: 52})
	if err != nil {
		t.Fatalf("Count 52: %v", err)
	}
	if len(got) != 52 {
		t.Fatalf("Count 52: got %d occurrences, want 52", len(got))
	}
	if got[51].Index != 51 {
		t.Errorf("Count 52: last Index = %d, want 51", got[51].Index)
	}

	_, err = Expand(loc, first, 30*time.Minute, Rule{Every: 1, Count: 53})
	wantFieldError(t, err, ErrCount, "Count")
	if strings.Contains(err.Error(), "53") {
		t.Errorf("error %q leaks the offending value", err)
	}
}

func TestUntilGiving53OccurrencesRefused(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	// Until the date of the 52nd occurrence is accepted, the 53rd is refused.
	ok, err := Expand(loc, first, 30*time.Minute, Rule{Every: 1, Until: first.AddDate(0, 0, 7*51)})
	if err != nil {
		t.Fatalf("Until allowing 52 occurrences: %v", err)
	}
	if len(ok) != 52 {
		t.Fatalf("Until allowing 52 occurrences: got %d, want 52", len(ok))
	}

	_, err = Expand(loc, first, 30*time.Minute, Rule{Every: 1, Until: first.AddDate(0, 0, 7*52)})
	wantFieldError(t, err, ErrUntil, "Until")
	if strings.Contains(err.Error(), "53") {
		t.Errorf("error %q leaks the offending value", err)
	}

	// A wider gap is not refused for length alone: 26 occurrences over a year.
	year, err := Expand(loc, first, 30*time.Minute, Rule{Every: 4, Until: first.AddDate(1, 0, 0)})
	if err != nil {
		t.Fatalf("Every 4 weeks over a year: %v", err)
	}
	if len(year) != 14 {
		t.Fatalf("Every 4 weeks over a year: got %d occurrences, want 14", len(year))
	}
}

func TestEveryZeroAndFiveRefused(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	for _, every := range []int{0, 5, -1, 7} {
		_, err := Expand(loc, first, time.Hour, Rule{Every: every, Count: 4})
		wantFieldError(t, err, ErrEvery, "Every")
	}
	for _, every := range []int{1, 2, 3, 4} {
		if _, err := Expand(loc, first, time.Hour, Rule{Every: every, Count: 4}); err != nil {
			t.Errorf("Every %d: %v, want accepted", every, err)
		}
	}
}

func TestBothAndNeitherOfCountAndUntilRefused(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)
	until := first.AddDate(0, 0, 7*3)

	// Both set.
	_, err := Expand(loc, first, time.Hour, Rule{Every: 1, Count: 4, Until: until})
	wantFieldError(t, err, ErrCountUntil, "Count")
	if !strings.Contains(err.Error(), "Until") {
		t.Errorf("error %q does not name Until", err)
	}

	// Neither set: an open-ended series is refused.
	_, err = Expand(loc, first, time.Hour, Rule{Every: 1})
	wantFieldError(t, err, ErrCountUntil, "Count")
	if !strings.Contains(err.Error(), "Until") {
		t.Errorf("error %q does not name Until", err)
	}

	// A Count outside its range is refused by name, not by value.
	_, err = Expand(loc, first, time.Hour, Rule{Every: 1, Count: -3})
	wantFieldError(t, err, ErrCount, "Count")
}

func TestFirstStartAndLengthAndLocRefused(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)

	_, err := Expand(loc, time.Time{}, time.Hour, Rule{Every: 1, Count: 4})
	wantFieldError(t, err, ErrFirstStart, "firstStart")

	_, err = Expand(loc, first, -time.Minute, Rule{Every: 1, Count: 4})
	wantFieldError(t, err, ErrLength, "length")

	_, err = Expand(nil, first, time.Hour, Rule{Every: 1, Count: 4})
	wantFieldError(t, err, ErrLocation, "loc")

	// A zero length is allowed: Start equals End.
	got, err := Expand(loc, first, 0, Rule{Every: 1, Count: 1})
	if err != nil {
		t.Fatalf("zero length: %v", err)
	}
	if !got[0].Start.Equal(got[0].End) {
		t.Errorf("zero length: Start = %s, End = %s, want them equal", got[0].Start, got[0].End)
	}
}

func TestSkipHolidayKeepsIndexes(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)
	series, err := Expand(loc, first, time.Hour, Rule{Every: 1, Count: 10})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}

	// The SYNTH clinic is shut on 2026-11-23, which is index 4.
	got := Skip(series, loc, []string{"2026-11-23"})
	if len(got) != 9 {
		t.Fatalf("got %d occurrences after Skip, want 9", len(got))
	}
	wantIndexes := []int{0, 1, 2, 3, 5, 6, 7, 8, 9}
	for i, want := range wantIndexes {
		if got[i].Index != want {
			t.Errorf("after Skip %d: Index = %d, want %d", i, got[i].Index, want)
		}
	}
	for _, o := range got {
		if o.Start.In(loc).Format(dateLayout) == "2026-11-23" {
			t.Errorf("skipped date still present with Index %d", o.Index)
		}
	}
	if len(series) != 10 || series[4].Index != 4 {
		t.Errorf("Skip modified its input")
	}

	// Several dates at once, plus an entry that is not a date and a date with
	// no occurrence: only the matching occurrences go.
	got = Skip(series, loc, []string{"2026-10-26", "2026-12-07", "2026-11-27", "closed", "2026-13-45"})
	if len(got) != 8 {
		t.Fatalf("got %d occurrences after skipping two dates, want 8", len(got))
	}
	for _, o := range got {
		if o.Index == 0 || o.Index == 6 {
			t.Errorf("occurrence %d was not removed", o.Index)
		}
	}

	// No dates and a nil loc keep everything.
	if all := Skip(series, loc, nil); len(all) != 10 {
		t.Errorf("Skip with no dates: got %d occurrences, want 10", len(all))
	}
	if all := Skip(series, nil, []string{"2026-11-23"}); len(all) != 10 {
		t.Errorf("Skip with a nil loc: got %d occurrences, want 10", len(all))
	}
}

func TestSplitAtZeroMiddleAndLast(t *testing.T) {
	loc := mustChicago(t)
	first := time.Date(2026, 10, 26, 15, 0, 0, 0, loc)
	series, err := Expand(loc, first, time.Hour, Rule{Every: 1, Count: 10})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}

	for _, tc := range []struct {
		name      string
		fromIndex int
		wantLen   [2]int
	}{
		{name: "at zero", fromIndex: 0, wantLen: [2]int{0, 10}},
		{name: "in the middle", fromIndex: 4, wantLen: [2]int{4, 6}},
		{name: "at the last", fromIndex: 9, wantLen: [2]int{9, 1}},
		{name: "past the last", fromIndex: 10, wantLen: [2]int{10, 0}},
	} {
		before, after := Split(series, tc.fromIndex)
		if len(before) != tc.wantLen[0] {
			t.Errorf("%s: before holds %d occurrences, want %d", tc.name, len(before), tc.wantLen[0])
		}
		if len(after) != tc.wantLen[1] {
			t.Errorf("%s: after holds %d occurrences, want %d", tc.name, len(after), tc.wantLen[1])
		}
		for i, o := range before {
			if o.Index != i {
				t.Errorf("%s: before %d: Index = %d, want %d", tc.name, i, o.Index, i)
			}
		}
		for i, o := range after {
			if want := tc.fromIndex + i; o.Index != want {
				t.Errorf("%s: after %d: Index = %d, want %d", tc.name, i, o.Index, want)
			}
		}
		if len(before) > 0 && len(after) > 0 {
			if !before[len(before)-1].Start.Before(after[0].Start) {
				t.Errorf("%s: before does not end before after begins", tc.name)
			}
		}
	}

	before, after := Split(series, 4)
	before[0].Index = 999
	after[0].Index = -999
	if series[0].Index != 0 || series[4].Index != 4 {
		t.Errorf("Split returned slices that share storage with the input")
	}

	// Split works on a series whose indexes have gaps after Skip.
	held := Skip(series, loc, []string{"2026-11-23"})
	b, a := Split(held, 7)
	if len(b) != 6 || len(a) != 3 {
		t.Fatalf("Split after Skip: got %d before and %d after, want 6 and 3", len(b), len(a))
	}
	if a[0].Index != 7 {
		t.Errorf("Split after Skip: first after Index = %d, want 7", a[0].Index)
	}
}
