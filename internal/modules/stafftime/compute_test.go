package stafftime

import (
	"testing"
	"time"
)

func punch(in time.Time, minutes int) Punch {
	out := in.Add(time.Duration(minutes) * time.Minute)
	return Punch{ID: "p", UserID: "u", In: in, Out: &out, Source: SourceSelf}
}

func at(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestBuildDaysAndTotals(t *testing.T) {
	c := cfg(Biweekly)
	p := c.PeriodFor(Date(2026, 11, 22))
	ps := []Punch{punch(at(2026, 11, 23, 9, 0), 240), punch(at(2026, 11, 23, 13, 30), 210), punch(at(2026, 11, 24, 9, 0), 61)}
	ts := c.Build(p, SheetRow{UserID: "u"}, ps, nil)
	if ts.Status != StatusOpen || len(ts.Days) != 14 || ts.Days[1].Worked != 450 || ts.Days[2].Worked != 61 {
		t.Fatalf("days: %+v", ts.Days[:3])
	}
	if ts.Regular != 511 || ts.Overtime != 0 || len(ts.Weeks) != 2 || ts.Days[0].Scheduled != nil {
		t.Fatalf("totals: %+v", ts)
	}
}

func TestBuildOvertimeWeekly(t *testing.T) {
	c := cfg(Weekly)
	p := c.PeriodFor(Date(2026, 11, 22))
	var ps []Punch
	for d := 22; d <= 26; d++ { // five 9-hour days: 45 h
		ps = append(ps, punch(at(2026, 11, d, 8, 0), 540))
	}
	ts := c.Build(p, SheetRow{}, ps, nil)
	if ts.Regular != 2400 || ts.Overtime != 300 {
		t.Fatalf("regular %d overtime %d", ts.Regular, ts.Overtime)
	}
	c.OvertimeWeekly = 0
	ts = c.Build(p, SheetRow{}, ps, nil)
	if ts.Regular != 2700 || ts.Overtime != 0 {
		t.Fatalf("no split: regular %d overtime %d", ts.Regular, ts.Overtime)
	}
}

// A workweek that starts in the period before counts its earlier days
// toward overtime, but only the period's days are paid here.
func TestBuildOvertimeAcrossPeriods(t *testing.T) {
	c := cfg(Semimonthly)
	p := c.PeriodFor(Date(2026, 12, 16)) // Wed 16 Dec; the workweek began Sun 13 Dec
	var ps []Punch
	for d := 13; d <= 17; d++ { // Sun to Thu, 10 h each
		ps = append(ps, punch(at(2026, 12, d, 8, 0), 600))
	}
	ts := c.Build(p, SheetRow{}, ps, nil)
	// Sun-Tue (30 h) belong to the earlier period. Wed brings the week to
	// 40 h, so Wed is regular and Thu is all overtime.
	if ts.Weeks[0].Start != "2026-12-13" || ts.Regular != 600 || ts.Overtime != 600 {
		t.Fatalf("weeks %+v regular %d overtime %d", ts.Weeks, ts.Regular, ts.Overtime)
	}
}

func TestBuildFlagsAndSchedule(t *testing.T) {
	c := cfg(Weekly)
	p := c.PeriodFor(Date(2026, 11, 22))
	open := Punch{ID: "o", In: at(2026, 11, 25, 9, 0), Source: SourceSelf}
	long := punch(at(2026, 11, 23, 0, 0), 17*60)
	added := punch(at(2026, 11, 24, 9, 0), 60)
	added.Source = SourceAdmin
	ts := c.Build(p, SheetRow{Status: StatusSubmitted}, []Punch{open, long, added}, map[string]int{"2026-11-23": 480})
	want := []string{FlagOpenPunch, FlagLongPunch, FlagEdited}
	if len(ts.Flags) != 3 || ts.Flags[0] != want[0] || ts.Flags[1] != want[1] || ts.Flags[2] != want[2] {
		t.Fatalf("flags %v", ts.Flags)
	}
	if ts.Status != StatusSubmitted || *ts.Days[1].Scheduled != 480 || *ts.Days[0].Scheduled != 0 {
		t.Fatal("status or schedule")
	}
}

// A punch across midnight belongs to its clock-in day.
func TestBuildMidnightPunch(t *testing.T) {
	c := cfg(Weekly)
	p := c.PeriodFor(Date(2026, 11, 22))
	ts := c.Build(p, SheetRow{}, []Punch{punch(at(2026, 11, 23, 22, 0), 240)}, nil)
	if ts.Days[1].Worked != 240 || ts.Days[2].Worked != 0 {
		t.Fatalf("midnight: %d %d", ts.Days[1].Worked, ts.Days[2].Worked)
	}
}

func TestBuildInTimeZone(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no tz database")
	}
	c := cfg(Weekly)
	c.Loc = la
	p := c.PeriodFor(Date(2026, 11, 22))
	// 2026-11-24 03:00 UTC is 2026-11-23 19:00 in Los Angeles.
	ts := c.Build(p, SheetRow{}, []Punch{punch(at(2026, 11, 24, 3, 0), 60)}, nil)
	if ts.Days[1].Worked != 60 {
		t.Fatalf("zone: %+v", ts.Days[1])
	}
	if !c.FetchTo(p).Equal(time.Date(2026, 11, 29, 0, 0, 0, 0, la)) {
		t.Fatal("FetchTo")
	}
}
