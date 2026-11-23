package stafftime

import (
	"time"
)

// PayPeriod is how a business cuts its pay periods.
type PayPeriod string

const (
	Weekly      PayPeriod = "weekly"
	Biweekly    PayPeriod = "biweekly"
	Semimonthly PayPeriod = "semimonthly"
)

// Config is one business's staff time settings.
type Config struct {
	Pay      PayPeriod
	Anchor   time.Time // a date that starts a weekly or biweekly period
	Workweek time.Weekday
	// OvertimeWeekly is the minutes in a workweek past which time is
	// overtime; 0 means no split.
	OvertimeWeekly int
	Loc            *time.Location
}

// Period is a pay period: Start to End, both inclusive, as dates.
type Period struct {
	Start time.Time `json:"-"`
	End   time.Time `json:"-"`
}

const dateLayout = "2006-01-02"

// Date returns the calendar date y-m-d as midnight UTC: the form every date
// in this package takes, so date arithmetic never meets a DST change.
func Date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// ParseDate reads YYYY-MM-DD.
func ParseDate(s string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, s)
	if err != nil || t.Format(dateLayout) != s {
		return time.Time{}, false
	}
	return t, true
}

// FormatDate writes YYYY-MM-DD.
func FormatDate(t time.Time) string { return t.Format(dateLayout) }

// DayOf is the calendar date of instant t in loc.
func DayOf(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return Date(y, m, d)
}

// StartOfDay is the instant date begins in loc.
func StartOfDay(date time.Time, loc *time.Location) time.Time {
	y, m, d := date.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func addDays(d time.Time, n int) time.Time { return d.AddDate(0, 0, n) }

func daysBetween(a, b time.Time) int { return int(b.Sub(a).Hours() / 24) }

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// PeriodFor is the pay period that holds date.
func (c Config) PeriodFor(date time.Time) Period {
	switch c.Pay {
	case Semimonthly:
		y, m, d := date.Date()
		if d <= 15 {
			return Period{Start: Date(y, m, 1), End: Date(y, m, 15)}
		}
		return Period{Start: Date(y, m, 16), End: addDays(Date(y, m+1, 1), -1)}
	case Weekly:
		return c.fixed(date, 7)
	default:
		return c.fixed(date, 14)
	}
}

func (c Config) fixed(date time.Time, n int) Period {
	k := floorDiv(daysBetween(c.Anchor, date), n)
	start := addDays(c.Anchor, k*n)
	return Period{Start: start, End: addDays(start, n-1)}
}

// IsPeriodStart reports whether date starts a pay period.
func (c Config) IsPeriodStart(date time.Time) bool { return c.PeriodFor(date).Start.Equal(date) }

// Periods returns the period holding around and the n periods before it,
// newest first.
func (c Config) Periods(around time.Time, n int) []Period {
	p := c.PeriodFor(around)
	out := []Period{p}
	for i := 0; i < n; i++ {
		p = c.PeriodFor(addDays(p.Start, -1))
		out = append(out, p)
	}
	return out
}

// WeekStart is the first day of the workweek that holds date.
func (c Config) WeekStart(date time.Time) time.Time {
	back := (int(date.Weekday()) - int(c.Workweek) + 7) % 7
	return addDays(date, -back)
}
