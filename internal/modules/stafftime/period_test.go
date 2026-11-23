package stafftime

import (
	"testing"
	"time"
)

func cfg(pay PayPeriod) Config {
	return Config{Pay: pay, Anchor: Date(2026, 1, 4), Workweek: time.Sunday, OvertimeWeekly: 2400, Loc: time.UTC}
}

func TestPeriodFor(t *testing.T) {
	cases := []struct {
		pay        PayPeriod
		date       time.Time
		start, end string
	}{
		{Biweekly, Date(2026, 1, 4), "2026-01-04", "2026-01-17"},
		{Biweekly, Date(2026, 1, 17), "2026-01-04", "2026-01-17"},
		{Biweekly, Date(2026, 1, 18), "2026-01-18", "2026-01-31"},
		{Biweekly, Date(2026, 1, 3), "2025-12-21", "2026-01-03"}, // before the anchor
		{Biweekly, Date(2026, 11, 23), "2026-11-22", "2026-12-05"},
		{Weekly, Date(2026, 11, 23), "2026-11-22", "2026-11-28"},
		{Weekly, Date(2025, 12, 31), "2025-12-28", "2026-01-03"},
		{Semimonthly, Date(2026, 2, 15), "2026-02-01", "2026-02-15"},
		{Semimonthly, Date(2026, 2, 16), "2026-02-16", "2026-02-28"},
		{Semimonthly, Date(2028, 2, 20), "2028-02-16", "2028-02-29"}, // leap year
		{Semimonthly, Date(2026, 12, 31), "2026-12-16", "2026-12-31"},
	}
	for _, c := range cases {
		p := cfg(c.pay).PeriodFor(c.date)
		if FormatDate(p.Start) != c.start || FormatDate(p.End) != c.end {
			t.Errorf("%s %s: got %s..%s, want %s..%s", c.pay, FormatDate(c.date), FormatDate(p.Start), FormatDate(p.End), c.start, c.end)
		}
	}
}

func TestPeriodsAndStarts(t *testing.T) {
	c := cfg(Biweekly)
	ps := c.Periods(Date(2026, 11, 23), 2)
	if len(ps) != 3 || FormatDate(ps[0].Start) != "2026-11-22" || FormatDate(ps[2].Start) != "2026-10-25" {
		t.Fatalf("periods: %v", ps)
	}
	if !c.IsPeriodStart(Date(2026, 11, 22)) || c.IsPeriodStart(Date(2026, 11, 23)) {
		t.Fatal("IsPeriodStart")
	}
	if !cfg(Semimonthly).IsPeriodStart(Date(2026, 3, 16)) {
		t.Fatal("semimonthly start")
	}
}

func TestWeekStart(t *testing.T) {
	c := cfg(Weekly)
	if got := FormatDate(c.WeekStart(Date(2026, 11, 25))); got != "2026-11-22" {
		t.Fatalf("sunday week: %s", got)
	}
	c.Workweek = time.Wednesday
	if got := FormatDate(c.WeekStart(Date(2026, 11, 25))); got != "2026-11-25" {
		t.Fatalf("wednesday week, on wednesday: %s", got)
	}
	if got := FormatDate(c.WeekStart(Date(2026, 11, 24))); got != "2026-11-18" {
		t.Fatalf("wednesday week, on tuesday: %s", got)
	}
}

func TestParseDate(t *testing.T) {
	for _, bad := range []string{"", "2026-1-04", "2026-02-30", "2026-01-04T00:00:00Z", "SYNTH"} {
		if _, ok := ParseDate(bad); ok {
			t.Errorf("ParseDate(%q) accepted", bad)
		}
	}
	if _, ok := ParseDate("2026-01-04"); !ok {
		t.Error("good date refused")
	}
}

func TestDayOfAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	// 2026-03-08 is 23 hours long in New York; 2026-11-01 is 25.
	for _, d := range []time.Time{Date(2026, 3, 8), Date(2026, 11, 1)} {
		start := StartOfDay(d, ny)
		end := StartOfDay(addDays(d, 1), ny)
		if DayOf(start, ny) != d || DayOf(end.Add(-time.Nanosecond), ny) != d || DayOf(end, ny) != addDays(d, 1) {
			t.Fatalf("day bounds wrong for %s", FormatDate(d))
		}
	}
}
