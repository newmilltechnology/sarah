// Package slots answers one question: when is this clinician free for an
// appointment of this length. It reads the clinician's opening hours and their
// booked appointments, and returns the appointment slots that fit the open,
// unbooked time.
//
// Privacy: free and busy time is P0. This package reads only the Start, End and
// Status of an appointment and returns only availability.Interval values, so a
// client reference, an appointment id and every other appointment field stop at
// this package: they are never returned, never compared with anything and never
// carried inside an error. Every dependency failure is returned as a fixed
// message that names the operation and holds no row data.
//
// There is no database and no network here, and no import of one. Hours and
// Booked are the two interfaces the PostgreSQL stores and the in-memory ones
// already satisfy, so a caller wires this package to whichever it has. This
// package imports no database package and nothing under
// internal/modules/clientrecord: its only repository imports are the
// Scheduling module's own types and the availability package that computes
// open and free time; this package computes slot time itself. The compile-time check that
// *schedsvc.MemoryStore satisfies Booked lives in this package's external test,
// because schedsvc reaches clientrecord's published reader and that import must
// not become one of this package's own.
//
// Free is the whole computation: it validates its input before it reads
// anything, then asks for the rules, the exceptions overlapping [from, to) and
// the appointments overlapping [from, to), then runs availability.Open and
// availability.Free, and computes the slots here on a grid anchored at local
// midnight in loc. Cancelled and LateCancelled appointments give their time
// back; every other status, known or not, keeps it, because time is busy
// unless it is provably free.
package slots

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/availability"
)

// maxRange is the longest range Free accepts, so one call can never walk an
// unbounded number of days.
const maxRange = 31 * 24 * time.Hour

// Hours supplies one clinician's opening hours. The Scheduling module's
// availability stores satisfy it, in PostgreSQL and in memory.
type Hours interface {
	Rules(ctx context.Context, tenantID, clinicianID string) ([]availability.WeeklyRule, error)
	Exceptions(ctx context.Context, tenantID, clinicianID string, from, to time.Time) ([]availability.Exception, error)
}

// Booked supplies one clinician's booked appointments. The Scheduling module's
// appointment stores satisfy it, in PostgreSQL and in memory.
type Booked interface {
	ListForClinician(ctx context.Context, tenantID, clinicianID string, from, to time.Time) ([]scheduling.Appointment, error)
}

// Errors of this package. Each carries a field name or an operation name and
// never a value, so an error from here is safe to log or to show to a client.
var (
	// ErrMissingDependency means New was given a nil Hours or a nil Booked.
	ErrMissingDependency = errors.New("slots: missing dependency")

	// ErrInvalid means Free was given input it refuses: a nil loc, a to that
	// is not after from, a length or step that is not positive, a step that is
	// not a whole divisor of 24 hours, a length over scheduling.MaxLength, or a
	// range longer than 31 days.
	ErrInvalid = errors.New("slots: invalid free-slot input")
)

// Finder computes free slots over one Hours source and one Booked source. It
// is safe for concurrent use once built: it holds no mutable state of its own,
// and each source is responsible for its own concurrency.
type Finder struct {
	hours  Hours
	booked Booked
}

// New returns a Finder over hours and booked. Both must be set; New returns
// ErrMissingDependency wrapped with the name of the missing one when one is
// nil, before anything is read.
func New(hours Hours, booked Booked) (*Finder, error) {
	if hours == nil {
		return nil, fmt.Errorf("slots: New: %w: hours", ErrMissingDependency)
	}
	if booked == nil {
		return nil, fmt.Errorf("slots: New: %w: booked", ErrMissingDependency)
	}
	return &Finder{hours: hours, booked: booked}, nil
}

// Free returns the slots of the given length that fit the clinician's open,
// unbooked time in [from, to), in UTC, sorted by start, and an empty slice
// rather than a nil when nothing is free. Slot starts sit on a clock grid
// anchored at local midnight in loc: a slot may start only at a local clock
// time whose hours and minutes since that local day's midnight are a whole
// multiple of step. Each free span yields the grid times t with span.Start <= t
// and t + length <= span.End, in order. A 09:00 local start stays a start on
// both sides of a daylight-saving change.
//
// Rules are read in loc, so a 09:00 rule opens at 09:00 on the clinic's own
// clock on either side of a daylight-saving change. Exceptions overlapping
// [from, to) close open time when they are Off and open time outside the weekly
// rules when they are Extra, with Off winning where the two overlap. Booked
// appointments overlapping [from, to) take their time out of the open time:
// Cancelled and LateCancelled are ignored, and Booked, Confirmed, NoShow,
// Attended and any status this package does not know all block time.
//
// Input is checked before any source is read. Free returns ErrInvalid, naming
// the field at fault, for a nil loc, a to that is not after from, a length or
// step that is not positive, a step where 24 hours is not a whole multiple of
// step, a length over scheduling.MaxLength, or a range over 31 days. A source
// that fails is returned as a fixed message naming the operation and wrapping
// that source's error: no tenant id, clinician id, appointment id or other row
// data is added. A rule availability cannot read is returned as it stands,
// since its message names a rule index and no value.
func (f *Finder) Free(ctx context.Context, tenantID, clinicianID string, loc *time.Location,
	from, to time.Time, length, step time.Duration) ([]availability.Interval, error) {

	if err := validate(loc, from, to, length, step); err != nil {
		return nil, err
	}

	rules, err := f.hours.Rules(ctx, tenantID, clinicianID)
	if err != nil {
		return nil, fmt.Errorf("slots: read opening hours: %w", err)
	}
	exceptions, err := f.hours.Exceptions(ctx, tenantID, clinicianID, from, to)
	if err != nil {
		return nil, fmt.Errorf("slots: read opening-hour exceptions: %w", err)
	}
	appointments, err := f.booked.ListForClinician(ctx, tenantID, clinicianID, from, to)
	if err != nil {
		return nil, fmt.Errorf("slots: read booked appointments: %w", err)
	}

	open, err := availability.Open(loc, rules, exceptions, from, to)
	if err != nil {
		return nil, err
	}
	free := availability.Free(open, busySpans(appointments))
	return clockSlots(free, loc, length, step), nil
}

// validate refuses input Free will not act on, naming the first field at fault
// and never its value.
func validate(loc *time.Location, from, to time.Time, length, step time.Duration) error {
	switch {
	case loc == nil:
		return fmt.Errorf("slots: Free: %w: loc", ErrInvalid)
	case !to.After(from):
		return fmt.Errorf("slots: Free: %w: to", ErrInvalid)
	case length <= 0:
		return fmt.Errorf("slots: Free: %w: length", ErrInvalid)
	case step <= 0:
		return fmt.Errorf("slots: Free: %w: step", ErrInvalid)
	case 24*time.Hour%step != 0:
		return fmt.Errorf("slots: Free: %w: step", ErrInvalid)
	case length > scheduling.MaxLength:
		return fmt.Errorf("slots: Free: %w: length", ErrInvalid)
	case to.Sub(from) > maxRange:
		return fmt.Errorf("slots: Free: %w: range", ErrInvalid)
	}
	return nil
}

// busySpans turns booked appointments into spans. Cancelled and LateCancelled
// give their time back, so they are skipped; every other status, known or not,
// keeps its time, because time is busy unless it is provably free. No field
// other than Start, End and Status is read.
func busySpans(appointments []scheduling.Appointment) []availability.Interval {
	spans := make([]availability.Interval, 0, len(appointments))
	for _, a := range appointments {
		if a.Status == scheduling.Cancelled || a.Status == scheduling.LateCancelled {
			continue
		}
		spans = append(spans, availability.Interval{Start: a.Start, End: a.End})
	}
	return spans
}

// clockSlots returns every slot of length that fits inside a free span, with
// starts on a grid anchored at local midnight in loc: a candidate start is a
// whole multiple of step past that local day's midnight, so a 09:00 local start
// is a start on both sides of a daylight-saving change. Each free span yields
// the grid times t with span.Start <= t and t + length <= span.End, in order.
// A candidate whose requested clock time falls inside a daylight-saving gap is
// dropped: time.Date normalises that missing clock time to an instant in the
// next hour, and converting that instant back with In(loc) no longer gives the
// clock time asked for. In a repeated hour the grid time is offered once, at the
// instant time.Date gives it. Results are in UTC, sorted by start, and the slice
// is empty rather than nil when nothing fits.
func clockSlots(free []availability.Interval, loc *time.Location, length, step time.Duration) []availability.Interval {
	slots := make([]availability.Interval, 0)
	perDay := int(24 * time.Hour / step)
	for _, span := range free {
		if !span.End.After(span.Start) {
			continue
		}
		first := span.Start.In(loc)
		year, month, day := first.Date()
		for {
			dayMidnight := time.Date(year, month, day, 0, 0, 0, 0, loc)
			if !dayMidnight.Before(span.End) {
				break
			}
			for i := 0; i < perDay; i++ {
				offset := time.Duration(i) * step
				start := localClockTime(year, month, day, offset, loc)
				hours := int(offset / time.Hour)
				offset -= time.Duration(hours) * time.Hour
				minutes := int(offset / time.Minute)
				offset -= time.Duration(minutes) * time.Minute
				seconds := int(offset / time.Second)
				offset -= time.Duration(seconds) * time.Second
				nanos := int(offset)
				local := start.In(loc)
				if local.Hour() != hours || local.Minute() != minutes || local.Second() != seconds || local.Nanosecond() != nanos {
					continue
				}
				if start.Before(span.Start) {
					continue
				}
				end := start.Add(length)
				if end.After(span.End) {
					continue
				}
				slots = append(slots, availability.Interval{Start: start.UTC(), End: end.UTC()})
			}
			day++
		}
	}
	slices.SortFunc(slots, func(a, b availability.Interval) int {
		return a.Start.Compare(b.Start)
	})
	return slots
}

// localClockTime builds the instant at offset past local midnight on the given
// local day. offset is below 24 hours, and it is split into clock components so
// time.Date places the start on the local clock rather than on an instant a
// fixed duration after midnight; that keeps 09:00 local across a daylight-saving
// change.
func localClockTime(year int, month time.Month, day int, offset time.Duration, loc *time.Location) time.Time {
	hours := int(offset / time.Hour)
	offset -= time.Duration(hours) * time.Hour
	minutes := int(offset / time.Minute)
	offset -= time.Duration(minutes) * time.Minute
	seconds := int(offset / time.Second)
	offset -= time.Duration(seconds) * time.Second
	nanos := int(offset)
	return time.Date(year, month, day, hours, minutes, seconds, nanos, loc)
}
