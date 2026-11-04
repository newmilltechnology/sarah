// Package recurrence expands a bounded weekly appointment rule into concrete
// occurrences. It uses the Go standard library only: no database, no network,
// no third-party module.
//
// A Rule repeats every one to four weeks and is always bounded: exactly one of
// Count or Until is set, and a series never holds more than 52 occurrences, so
// no series is open ended.
//
// Every occurrence keeps the wall-clock time of the first one in the caller's
// location across daylight-saving changes: a meeting at 15:00 local stays at
// 15:00 local even when the UTC offset shifts. Start and End of an Occurrence
// are returned in UTC. End is exactly Length after Start on the timeline, so a
// meeting is never longer or shorter because a clock changed in the middle.
//
// Calendar arithmetic is done with time.Date in the caller's location, so the
// rules for daylight-saving transitions, including a wall clock the location
// skips on a given day, are the time package's.
//
// Errors name the offending field (Every, Count, Until, firstStart, length)
// and never a value, so no schedule data travels inside an error string.
package recurrence

import (
	"errors"
	"time"
)

// Bounds of a Rule. Every is a whole number of weeks, and no series, whether
// bounded by Count or by Until, may hold more than maxCount occurrences.
const (
	minEveryWeeks = 1
	maxEveryWeeks = 4
	minCount      = 1
	maxCount      = 52
)

// dateLayout is the "YYYY-MM-DD" form of a local calendar date.
const dateLayout = "2006-01-02"

// Rule is a bounded weekly repeat. Every is the gap in weeks and must be from
// minEveryWeeks to maxEveryWeeks. Exactly one of Count or Until is set: Count
// is the number of occurrences, from minCount to maxCount, and Until is the
// last local date that may hold an occurrence. A Rule whose Until allows more
// than maxCount occurrences is refused.
type Rule struct {
	Every int
	Count int
	Until time.Time
}

// Occurrence is one appointment in an expanded series. Index is the position
// of the occurrence in the full series, counting from zero, and never changes
// when occurrences are removed or split. Start and End are in UTC.
type Occurrence struct {
	Index int
	Start time.Time
	End   time.Time
}

// Errors of this package. Each names the field at fault and carries no value.
var (
	ErrLocation   = errors.New("recurrence: invalid loc: a location is required")
	ErrEvery      = errors.New("recurrence: invalid Every: must be a whole number of weeks from 1 to 4")
	ErrCountUntil = errors.New("recurrence: invalid Count and Until: exactly one of them must be set")
	ErrCount      = errors.New("recurrence: invalid Count: must be from 1 to 52 occurrences")
	ErrUntil      = errors.New("recurrence: invalid Until: the series would hold more than 52 occurrences")
	ErrFirstStart = errors.New("recurrence: invalid firstStart: a first start time is required")
	ErrLength     = errors.New("recurrence: invalid length: must be positive")
)

// validate reports whether the rule itself is well formed.
func (r Rule) validate() error {
	if r.Every < minEveryWeeks || r.Every > maxEveryWeeks {
		return ErrEvery
	}
	if r.Count != 0 && (r.Count < minCount || r.Count > maxCount) {
		return ErrCount
	}
	hasCount := r.Count != 0
	hasUntil := !r.Until.IsZero()
	if hasCount == hasUntil {
		return ErrCountUntil
	}
	return nil
}

// dayOf returns t's local calendar date, stripped of clock time and zone.
func dayOf(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// Expand returns the occurrences of r. The first occurrence begins at
// firstStart; each later one falls Every weeks later and keeps firstStart's
// wall-clock time in loc, so the UTC offset may change while the local clock
// time does not. Each occurrence lasts length, and End is Start plus length on
// the timeline. Until is inclusive: an occurrence starting on Until's local
// date belongs to the series, even when Until itself is earlier in that day
// than the occurrence.
//
// A nil loc, a zero firstStart, a length of zero or less, or an invalid rule is
// refused; see the package errors. An Until that falls before the first
// occurrence yields an empty series rather than an error, because it bounds
// the series in every reading.
func Expand(loc *time.Location, firstStart time.Time, length time.Duration, r Rule) ([]Occurrence, error) {
	if loc == nil {
		return nil, ErrLocation
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	if firstStart.IsZero() {
		return nil, ErrFirstStart
	}
	if length <= 0 {
		return nil, ErrLength
	}

	first := firstStart.In(loc)
	year, month, day := first.Date()
	hour, minute, second := first.Clock()
	nanosecond := first.Nanosecond()

	hasUntil := !r.Until.IsZero()
	untilDay := dayOf(r.Until.In(loc))

	capHint := r.Count
	if capHint <= 0 {
		capHint = maxCount
	}
	occ := make([]Occurrence, 0, capHint)

	for i := 0; ; i++ {
		if r.Count > 0 && i >= r.Count {
			break
		}
		start := time.Date(year, month, day+7*r.Every*i, hour, minute, second, nanosecond, loc)
		if hasUntil && dayOf(start).After(untilDay) {
			break
		}
		if r.Count == 0 && len(occ) >= maxCount {
			return nil, ErrUntil
		}
		occ = append(occ, Occurrence{
			Index: i,
			Start: start.UTC(),
			End:   start.Add(length).UTC(),
		})
	}
	return occ, nil
}

// Skip returns the occurrences that do not start on one of the given local
// dates, which are "YYYY-MM-DD" strings read in loc. Index values are kept
// unchanged, so a removed occurrence leaves its index behind. Occurrences are
// returned in their original order. Entries that are not a valid
// "YYYY-MM-DD" date, and a nil loc, match nothing and are ignored. The input
// slice is never modified.
func Skip(occ []Occurrence, loc *time.Location, dates []string) []Occurrence {
	if len(occ) == 0 || len(dates) == 0 || loc == nil {
		return occ
	}
	skip := make(map[string]struct{}, len(dates))
	for _, d := range dates {
		if t, err := time.Parse(dateLayout, d); err == nil {
			skip[t.Format(dateLayout)] = struct{}{}
		}
	}
	out := make([]Occurrence, 0, len(occ))
	for _, o := range occ {
		if _, drop := skip[o.Start.In(loc).Format(dateLayout)]; drop {
			continue
		}
		out = append(out, o)
	}
	return out
}

// Split divides a series for a "this and following" edit. before holds the
// occurrences whose Index is below fromIndex and after holds the rest, from
// fromIndex onwards, so the occurrence at fromIndex belongs to after. Index
// values are kept unchanged on both sides. The returned slices are new and
// share no storage with occ.
func Split(occ []Occurrence, fromIndex int) (before, after []Occurrence) {
	for _, o := range occ {
		if o.Index < fromIndex {
			before = append(before, o)
		} else {
			after = append(after, o)
		}
	}
	return before, after
}
