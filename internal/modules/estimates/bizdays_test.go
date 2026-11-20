package estimates

import (
	"testing"
	"time"

	"newmill-platform/internal/modules/estimates/estapi"
)

func day(y int, m time.Month, d int) estapi.Date { return estapi.Date{Year: y, Month: m, Day: d} }

func TestUSFederalHolidays(t *testing.T) {
	// Worked out by hand from a calendar:
	// 2026: Jan 1 is a Thursday; July 4 is a Saturday, observed Friday July 3;
	// Juneteenth and Christmas fall on Fridays; Nov 11 is a Wednesday.
	want2026 := []estapi.Date{
		day(2026, 1, 1), day(2026, 1, 19), day(2026, 2, 16), day(2026, 5, 25), day(2026, 6, 19),
		day(2026, 7, 3), day(2026, 9, 7), day(2026, 10, 12), day(2026, 11, 11), day(2026, 11, 26), day(2026, 12, 25),
	}
	// 2027: June 19 is a Saturday (observed Friday June 18); July 4 is a
	// Sunday (observed Monday July 5); Christmas is a Saturday (observed
	// Friday Dec 24).
	want2027 := []estapi.Date{
		day(2027, 1, 1), day(2027, 1, 18), day(2027, 2, 15), day(2027, 5, 31), day(2027, 6, 18),
		day(2027, 7, 5), day(2027, 9, 6), day(2027, 10, 11), day(2027, 11, 11), day(2027, 11, 25), day(2027, 12, 24),
	}
	for year, want := range map[int][]estapi.Date{2026: want2026, 2027: want2027} {
		got := USFederalHolidays(year)
		if len(got) != len(want) {
			t.Fatalf("%d: %d holidays", year, len(got))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%d holiday %d = %v, want %v", year, i, got[i], want[i])
			}
		}
	}
}

func TestCalendar(t *testing.T) {
	c := DefaultCalendar(2026)
	if c.IsBusinessDay(day(2026, 11, 11)) || c.IsBusinessDay(day(2026, 11, 14)) || !c.IsBusinessDay(day(2026, 11, 12)) {
		t.Error("IsBusinessDay wrong around Veterans Day")
	}
	if got := c.AddBusinessDays(day(2026, 11, 10), 1); got != day(2026, 11, 12) {
		t.Errorf("AddBusinessDays over a holiday = %v", got)
	}
	if got := c.AddBusinessDays(day(2026, 11, 13), 1); got != day(2026, 11, 16) {
		t.Errorf("AddBusinessDays over a weekend = %v", got)
	}
	if n := c.BusinessDaysBetween(day(2026, 11, 2), day(2026, 11, 16)); n != 8 {
		t.Errorf("BusinessDaysBetween = %d, want 8", n)
	}
	if n := c.BusinessDaysBetween(day(2026, 11, 16), day(2026, 11, 2)); n != 0 {
		t.Errorf("reversed = %d", n)
	}
	if got := c.PreviousBusinessDay(day(2026, 11, 30)); got != day(2026, 11, 27) {
		t.Errorf("PreviousBusinessDay = %v", got)
	}
	own := CalendarFor(false, []estapi.Date{day(2026, 11, 27)}, 2026)
	if own.IsBusinessDay(day(2026, 11, 27)) || !own.IsBusinessDay(day(2026, 11, 26)) {
		t.Error("CalendarFor without federal holidays wrong")
	}
}

func TestDeadlines(t *testing.T) {
	c := DefaultCalendar(2026)
	cases := []struct {
		name     string
		got      Due
		required bool
		by       estapi.Date
		rule     string
	}{
		// Mon 11-02 for Mon 11-16: business days strictly between are
		// 11-03..06 (4) and 11-09, 10, 12, 13 (Veterans Day 11-11 closed)
		// = 8, so at least 3 but under 10: due 1 business day after, 11-03.
		{"3 to 9 days", DueOnScheduling(c, day(2026, 11, 2), day(2026, 11, 16)), true, day(2026, 11, 3), RuleScheduled3},
		// Mon 11-02 for Mon 11-30: 17 business days between (Thanksgiving
		// 11-26 closed), so 10 or more: due 3 business days after, 11-05.
		{"10 or more", DueOnScheduling(c, day(2026, 11, 2), day(2026, 11, 30)), true, day(2026, 11, 5), RuleScheduled10},
		// Mon 11-09 for 12-07: 3 business days after 11-09 skips 11-11:
		// 11-10, 11-12, 11-13.
		{"10 or more over a holiday", DueOnScheduling(c, day(2026, 11, 9), day(2026, 12, 7)), true, day(2026, 11, 13), RuleScheduled10},
		// Fri 11-13 for Tue 11-17: one business day between (11-16).
		{"under 3", DueOnScheduling(c, day(2026, 11, 13), day(2026, 11, 17)), false, estapi.Date{}, RuleUnder3},
		{"service before scheduling", DueOnScheduling(c, day(2026, 11, 17), day(2026, 11, 13)), false, estapi.Date{}, RuleUnder3},
		// Wed 11-25 request: 11-26 closed, Fri 11-27 (1), Mon 11-30 (2),
		// Tue 12-01 (3).
		{"request", DueOnRequest(c, day(2026, 11, 25)), true, day(2026, 12, 1), RuleRequested},
		// A Monday service: the Friday before.
		{"scope change", DueOnChange(c, day(2026, 11, 30)), true, day(2026, 11, 27), RuleScopeChanged},
	}
	for _, tc := range cases {
		if tc.got.Required != tc.required || tc.got.By != tc.by || tc.got.Rule != tc.rule {
			t.Errorf("%s: got %+v", tc.name, tc.got)
		}
	}
}
