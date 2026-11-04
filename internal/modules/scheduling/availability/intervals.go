package availability

import (
	"slices"
	"time"
)

// Free returns the open time that is not booked, so what is left is free time:
// open minus booked. Neither input needs to be sorted or merged; touching or
// overlapping open spans are merged first, and booked time outside open has no
// effect. The result is in UTC, sorted by start, and no two of its spans touch
// or overlap. Nothing is booked, nothing is open, or everything is booked, and
// the result is nil: time is closed unless it is provably open.
func Free(open, booked []Interval) []Interval {
	return subtract(normalize(open), normalize(booked))
}

// Slots returns every slot of the given length that fits entirely inside
// open time. Starts come from a step grid anchored on the Start of each open
// span: that span yields slots starting at its Start plus zero, one, two and
// more steps, and a slot is kept only while it ends at or before the end of
// that span. Each span keeps its own grid, so open spans are not merged
// first, and slots come back in input order. A span shorter than length
// yields nothing, and a length or step of zero or less yields nothing.
func Slots(open []Interval, length, step time.Duration) []Interval {
	if length <= 0 || step <= 0 {
		return nil
	}
	var slots []Interval
	for _, span := range open {
		if !span.End.After(span.Start) {
			continue
		}
		for start := span.Start; !start.Add(length).After(span.End); start = start.Add(step) {
			slots = append(slots, Interval{Start: start, End: start.Add(length)})
		}
	}
	return slots
}

// Conflicts returns the indexes in existing of the spans that overlap
// candidate, in ascending order. Spans are half-open, so an existing span
// that ends where candidate starts, or starts where candidate ends, only
// touches it and is not a conflict. An empty existing span overlaps nothing.
// Nothing overlaps, and the result is nil.
func Conflicts(existing []Interval, candidate Interval) []int {
	var hits []int
	for i, span := range existing {
		if !span.End.After(span.Start) {
			continue
		}
		if span.Start.Before(candidate.End) && candidate.Start.Before(span.End) {
			hits = append(hits, i)
		}
	}
	return hits
}

// normalize drops empty spans, sorts the rest by start and then end, and
// merges spans that touch or overlap into one. The result is in UTC. The
// input slice is not modified.
func normalize(spans []Interval) []Interval {
	kept := make([]Interval, 0, len(spans))
	for _, span := range spans {
		if span.End.After(span.Start) {
			kept = append(kept, span)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	slices.SortFunc(kept, func(a, b Interval) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return a.End.Compare(b.End)
	})
	merged := make([]Interval, 0, len(kept))
	for _, span := range kept {
		if n := len(merged); n > 0 && !span.Start.After(merged[n-1].End) {
			if span.End.After(merged[n-1].End) {
				merged[n-1].End = span.End
			}
			continue
		}
		merged = append(merged, span)
	}
	for i := range merged {
		merged[i].Start = merged[i].Start.UTC()
		merged[i].End = merged[i].End.UTC()
	}
	return merged
}

// subtract removes every span of holes from open and returns what is left.
// Both inputs must already be normalized, so holes are sorted, merged and
// free of empty spans.
func subtract(open, holes []Interval) []Interval {
	if len(open) == 0 || len(holes) == 0 {
		return open
	}
	var left []Interval
	for _, span := range open {
		cur := span
		for _, hole := range holes {
			if !hole.Start.Before(cur.End) || !cur.Start.Before(hole.End) {
				continue
			}
			if hole.Start.After(cur.Start) {
				left = append(left, Interval{Start: cur.Start, End: hole.Start})
			}
			cur.Start = hole.End
			if !cur.Start.Before(cur.End) {
				break
			}
		}
		if cur.Start.Before(cur.End) {
			left = append(left, Interval{Start: cur.Start, End: cur.End})
		}
	}
	return left
}
