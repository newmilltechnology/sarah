// Package availability computes when a clinician is open from weekly rules
// and dated exceptions, with no database and no network.
//
// The package knows only clinician time, never clients: an Interval holds no
// name, identifier or any other personal data, so nothing produced here is
// PHI and there is nothing to redact. Every input and output is a time.Time.
//
// WeeklyRule times are read in a clinic *time.Location, so a 09:00 rule
// means 09:00 on the clinic's own clock on every matching weekday, across a
// daylight-saving change or not, while every interval returned is in UTC.
//
// Deny by default: time is closed unless a rule or an Extra exception opens
// it, and input this package cannot understand, such as a malformed "HH:MM",
// is an error naming the offending rule rather than being ignored.
package availability

import (
	"errors"
	"fmt"
	"time"
)

// Interval is a half-open span of time: it runs from Start up to but not
// including End. Because spans are half-open, one that ends at 12:00 and one
// that starts at 12:00 only touch, and touching spans read as continuous
// time.
type Interval struct {
	Start time.Time
	End   time.Time
}

// WeeklyRule is an opening window that repeats on one weekday. Start and End
// are local clinic clock times in "HH:MM" 24-hour form. End must be later
// than Start on the same day, so a rule never runs past midnight.
type WeeklyRule struct {
	Weekday time.Weekday
	Start   string
	End     string
}

// ExceptionKind is what an Exception does to open time.
type ExceptionKind int

const (
	// Off closes time: it removes anything a rule would have opened and
	// anything an Extra opened as well. Where Off and Extra overlap, Off
	// wins.
	Off ExceptionKind = iota
	// Extra opens time outside the weekly rules, such as an added clinic
	// session on a day the clinic is otherwise closed.
	Extra
)

// String returns "off", "extra", or kind(n) for a value that is neither.
func (k ExceptionKind) String() string {
	switch k {
	case Off:
		return "off"
	case Extra:
		return "extra"
	default:
		return fmt.Sprintf("kind(%d)", int(k))
	}
}

// Exception is a dated span that changes open time once: Off closes it,
// Extra opens it. Start and End are absolute instants, so an Exception can
// cover part of a day, several days, or the edge of a rule. An Exception
// whose End is not after its Start changes nothing.
type Exception struct {
	Start time.Time
	End   time.Time
	Kind  ExceptionKind
}

// Open returns the clinician's open intervals between from and to, in UTC,
// sorted by start and merged where they touch or overlap. Nothing is open
// unless a rule or an Extra opens it.
//
// Rules are applied in loc: each one opens its weekday at the clock time
// named there, so a 09:00 rule still opens at 09:00 clinic time on the far
// side of a daylight-saving change even though its UTC instant has moved. A
// rule time that falls inside a daylight-saving gap or a repeated hour keeps
// the single instant time.Date gives it. Exceptions carry absolute times and
// are clipped to from and to. Off removes time, Extra adds time, and where
// the two overlap Off wins.
//
// Every rule is validated before any time is computed, so a bad rule is an
// error even when from and to leave nothing to do. The error names the index
// in rules of the first bad rule: one whose Start or End is not a valid
// "HH:MM" 24-hour clock time, or whose End is not after its Start. An
// Exception.Kind that is neither Off nor Extra is an error naming its index
// in exceptions, and a nil loc is an error. When to is not after from, or
// nothing is open in the range, the result is nil.
func Open(loc *time.Location, rules []WeeklyRule, exceptions []Exception, from, to time.Time) ([]Interval, error) {
	if loc == nil {
		return nil, errors.New("availability: Open needs a non-nil *time.Location")
	}
	parsed, err := parseRules(rules)
	if err != nil {
		return nil, err
	}
	var extra, off []Interval
	for i, ex := range exceptions {
		if ex.Kind != Off && ex.Kind != Extra {
			return nil, fmt.Errorf("availability: exception %d: unknown kind %d", i, int(ex.Kind))
		}
		span, ok := clip(Interval{Start: ex.Start, End: ex.End}, from, to)
		if !ok {
			continue
		}
		if ex.Kind == Extra {
			extra = append(extra, span)
		} else {
			off = append(off, span)
		}
	}
	opened := ruleSpans(loc, parsed, from, to)
	opened = append(opened, extra...)
	return subtract(normalize(opened), normalize(off)), nil
}

// parsedRule is a WeeklyRule whose clock times are minutes past local
// midnight.
type parsedRule struct {
	weekday  time.Weekday
	startMin int
	endMin   int
}

// parseRules validates every rule and turns the clock times into minutes
// past midnight. The first bad rule is an error naming its index in rules.
func parseRules(rules []WeeklyRule) ([]parsedRule, error) {
	parsed := make([]parsedRule, 0, len(rules))
	for i, r := range rules {
		startMin, err := parseClock(r.Start)
		if err != nil {
			return nil, fmt.Errorf("availability: rule %d: bad start: %w", i, err)
		}
		endMin, err := parseClock(r.End)
		if err != nil {
			return nil, fmt.Errorf("availability: rule %d: bad end: %w", i, err)
		}
		if endMin <= startMin {
			return nil, fmt.Errorf("availability: rule %d: end %q is not after start %q", i, r.End, r.Start)
		}
		parsed = append(parsed, parsedRule{weekday: r.Weekday, startMin: startMin, endMin: endMin})
	}
	return parsed, nil
}

// parseClock reads a strict "HH:MM" 24-hour clock time and returns minutes
// past midnight. Unpadded, signed, spaced or out-of-range parts, and any
// other shape, are an error.
func parseClock(text string) (int, error) {
	if len(text) != 5 || text[2] != ':' ||
		!digit(text, 0) || !digit(text, 1) || !digit(text, 3) || !digit(text, 4) {
		return 0, fmt.Errorf("%q, want \"HH:MM\" on a 24-hour clock", text)
	}
	hour := int(text[0]-'0')*10 + int(text[1]-'0')
	minute := int(text[3]-'0')*10 + int(text[4]-'0')
	if hour > 23 || minute > 59 {
		return 0, fmt.Errorf("%q, want \"HH:MM\" on a 24-hour clock", text)
	}
	return hour*60 + minute, nil
}

// digit reports whether s[i] is an ASCII digit. The caller guarantees i is a
// valid index.
func digit(s string, i int) bool {
	return s[i] >= '0' && s[i] <= '9'
}

// ruleSpans returns every rule window that falls in [from, to), walking the
// clinic's local calendar one day at a time from the day of from to the day
// of to. Each window is built with time.Date so it lands on the local clock
// time named by the rule, whichever side of a daylight-saving change that
// day is on.
func ruleSpans(loc *time.Location, rules []parsedRule, from, to time.Time) []Interval {
	if len(rules) == 0 || !to.After(from) {
		return nil
	}
	var spans []Interval
	first := from.In(loc)
	day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
	for day.Before(to) {
		year, month, date := day.Date()
		for _, r := range rules {
			if r.weekday != day.Weekday() {
				continue
			}
			span, ok := clip(Interval{
				Start: time.Date(year, month, date, r.startMin/60, r.startMin%60, 0, 0, loc),
				End:   time.Date(year, month, date, r.endMin/60, r.endMin%60, 0, 0, loc),
			}, from, to)
			if ok {
				spans = append(spans, span)
			}
		}
		day = time.Date(year, month, date+1, 0, 0, 0, 0, loc)
	}
	return spans
}

// clip returns the part of span that lies in [from, to), and reports whether
// any of it does. A span that is empty, or lies wholly outside the range, is
// dropped.
func clip(span Interval, from, to time.Time) (Interval, bool) {
	if !span.End.After(span.Start) || !span.End.After(from) || !span.Start.Before(to) {
		return Interval{}, false
	}
	if span.Start.Before(from) {
		span.Start = from
	}
	if span.End.After(to) {
		span.End = to
	}
	return span, true
}
