package estimates

import (
	"time"

	"newmill-platform/internal/modules/estimates/estapi"
)

// Calendar counts business days for Good Faith Estimate deadlines: Monday to
// Friday, minus the clinic's closed days. 45 CFR 149.610 does not define
// "business day" in its own definitions (a), so the clinic's closed days are
// a setting (estimates.federal_holidays, estimates.closed_days).
type Calendar struct {
	closed map[estapi.Date]bool
}

// NewCalendar returns a Calendar closed on the given dates and on weekends.
func NewCalendar(closed []estapi.Date) Calendar {
	m := make(map[estapi.Date]bool, len(closed))
	for _, d := range closed {
		m[d] = true
	}
	return Calendar{closed: m}
}

// IsBusinessDay reports whether d is Monday to Friday and not closed.
func (c Calendar) IsBusinessDay(d estapi.Date) bool {
	switch d.Weekday() {
	case time.Saturday, time.Sunday:
		return false
	}
	return !c.closed[d]
}

// AddBusinessDays returns the n-th business day after d; d itself never
// counts. n below 1 is treated as 1.
func (c Calendar) AddBusinessDays(d estapi.Date, n int) estapi.Date {
	if n < 1 {
		n = 1
	}
	for n > 0 {
		d = d.AddDays(1)
		if c.IsBusinessDay(d) {
			n--
		}
	}
	return d
}

// BusinessDaysBetween counts the business days strictly after from and
// strictly before to; 0 when to is not after from.
func (c Calendar) BusinessDaysBetween(from, to estapi.Date) int {
	n := 0
	for d := from.AddDays(1); d.Before(to); d = d.AddDays(1) {
		if c.IsBusinessDay(d) {
			n++
		}
	}
	return n
}

// PreviousBusinessDay returns the nearest business day strictly before d.
func (c Calendar) PreviousBusinessDay(d estapi.Date) estapi.Date {
	for {
		d = d.AddDays(-1)
		if c.IsBusinessDay(d) {
			return d
		}
	}
}

// USFederalHolidays returns the observed dates of the eleven US federal
// holidays (5 U.S.C. 6103) in year. A fixed-date holiday on a Saturday is
// observed the Friday before, on a Sunday the Monday after.
func USFederalHolidays(year int) []estapi.Date {
	fixed := func(m time.Month, day int) estapi.Date {
		d := estapi.Date{Year: year, Month: m, Day: day}
		switch d.Weekday() {
		case time.Saturday:
			return d.AddDays(-1)
		case time.Sunday:
			return d.AddDays(1)
		}
		return d
	}
	return []estapi.Date{
		fixed(time.January, 1),
		nthWeekday(year, time.January, time.Monday, 3),
		nthWeekday(year, time.February, time.Monday, 3),
		lastWeekday(year, time.May, time.Monday),
		fixed(time.June, 19),
		fixed(time.July, 4),
		nthWeekday(year, time.September, time.Monday, 1),
		nthWeekday(year, time.October, time.Monday, 2),
		fixed(time.November, 11),
		nthWeekday(year, time.November, time.Thursday, 4),
		fixed(time.December, 25),
	}
}

func nthWeekday(year int, m time.Month, wd time.Weekday, n int) estapi.Date {
	d := estapi.Date{Year: year, Month: m, Day: 1}
	for d.Weekday() != wd {
		d = d.AddDays(1)
	}
	return d.AddDays(7 * (n - 1))
}

func lastWeekday(year int, m time.Month, wd time.Weekday) estapi.Date {
	d := estapi.Date{Year: year, Month: m + 1, Day: 1}.AddDays(-1)
	if m == time.December {
		d = estapi.Date{Year: year, Month: time.December, Day: 31}
	}
	for d.Weekday() != wd {
		d = d.AddDays(-1)
	}
	return d
}

// DefaultCalendar is closed on the US federal holidays of the years given.
func DefaultCalendar(years ...int) Calendar {
	return CalendarFor(true, nil, years...)
}

// CalendarFor is closed on the given days and, when federal is true, on the
// US federal holidays of the years given.
func CalendarFor(federal bool, closed []estapi.Date, years ...int) Calendar {
	all := append([]estapi.Date(nil), closed...)
	if federal {
		for _, y := range years {
			all = append(all, USFederalHolidays(y)...)
		}
	}
	return NewCalendar(all)
}
