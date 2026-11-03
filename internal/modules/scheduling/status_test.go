package scheduling

import (
	"errors"
	"testing"
	"time"
)

// Every value in these tests is synthetic: made-up times and made-up statuses.

var allStatuses = []Status{Booked, Confirmed, Cancelled, LateCancelled, NoShow, Attended}

// pair is one from/to combination.
type pair struct{ from, to Status }

// allowedPairs is the complete set of allowed moves. The test below walks all
// 36 pairs of the six statuses, so any pair missing from this map is asserted
// to be refused.
var allowedPairs = map[pair]bool{
	{Booked, Confirmed}:        true,
	{Booked, Cancelled}:        true,
	{Booked, LateCancelled}:    true,
	{Booked, NoShow}:           true,
	{Booked, Attended}:         true,
	{Confirmed, Cancelled}:     true,
	{Confirmed, LateCancelled}: true,
	{Confirmed, NoShow}:        true,
	{Confirmed, Attended}:      true,
}

func TestTransitionAllPairsOfStatuses(t *testing.T) {
	if got := len(allowedPairs); got != 9 {
		t.Fatalf("allowedPairs has %d entries, want 9", got)
	}
	seen := 0
	for _, from := range allStatuses {
		for _, to := range allStatuses {
			seen++
			err := Transition(from, to)
			if allowedPairs[pair{from, to}] {
				if err != nil {
					t.Errorf("Transition(%q, %q) = %v, want nil", from, to, err)
				}
				continue
			}
			if !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
	if seen != 36 {
		t.Errorf("walked %d pairs, want 36", seen)
	}
}

func TestTransitionFinalStatuses(t *testing.T) {
	for _, s := range []Status{Cancelled, LateCancelled, NoShow, Attended} {
		for _, to := range allStatuses {
			if err := Transition(s, to); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition: %q is final", s, to, err, s)
			}
		}
	}
}

func TestTransitionUnknownStatuses(t *testing.T) {
	unknown := []Status{Status(""), Status("BOOKED"), Status("late canceled"), Status("synth_unknown")}
	for _, from := range unknown {
		for _, to := range append(append([]Status{}, allStatuses...), unknown...) {
			if err := Transition(from, to); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
	for _, from := range allStatuses {
		for _, to := range unknown {
			if err := Transition(from, to); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
}

func TestTransitionErrorIsOneValue(t *testing.T) {
	err := Transition(Cancelled, Booked)
	if err != ErrInvalidTransition {
		t.Errorf("Transition returned %v, want the exported error value itself", err)
	}
}

func TestCancelStatus(t *testing.T) {
	start := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	window := 24 * time.Hour

	tests := []struct {
		name string
		now  time.Time
		want Status
	}{
		{"long before the window", start.Add(-30 * time.Hour), Cancelled},
		{"window minus 1ns", start.Add(-window - time.Nanosecond), Cancelled},
		{"exactly at the window boundary, which is late", start.Add(-window), LateCancelled},
		{"1ns inside the window", start.Add(-window + time.Nanosecond), LateCancelled},
		{"one hour before start", start.Add(-time.Hour), LateCancelled},
		{"exactly at start", start, LateCancelled},
		{"1ns after start", start.Add(time.Nanosecond), LateCancelled},
		{"an hour after start", start.Add(time.Hour), LateCancelled},
	}
	for _, tc := range tests {
		if got := CancelStatus(start, tc.now, window); got != tc.want {
			t.Errorf("%s: CancelStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCancelStatusZeroAndNegativeWindow(t *testing.T) {
	start := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	for _, window := range []time.Duration{0, -time.Minute} {
		if got := CancelStatus(start, start.Add(-time.Nanosecond), window); got != Cancelled {
			t.Errorf("window %v before start: CancelStatus = %q, want %q", window, got, Cancelled)
		}
		if got := CancelStatus(start, start, window); got != LateCancelled {
			t.Errorf("window %v at start: CancelStatus = %q, want %q", window, got, LateCancelled)
		}
		if got := CancelStatus(start, start.Add(time.Minute), window); got != LateCancelled {
			t.Errorf("window %v after start: CancelStatus = %q, want %q", window, got, LateCancelled)
		}
	}
}

func TestCancelStatusIgnoresZone(t *testing.T) {
	start := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	window := 2 * time.Hour
	other := time.FixedZone("synth-offset", 3600)
	inside := start.Add(-time.Hour).In(other)
	outside := start.Add(-3 * time.Hour).In(other)
	if got := CancelStatus(start.In(other), inside, window); got != LateCancelled {
		t.Errorf("CancelStatus with a non-UTC now inside the window = %q, want %q", got, LateCancelled)
	}
	if got := CancelStatus(start.In(other), outside, window); got != Cancelled {
		t.Errorf("CancelStatus with a non-UTC now outside the window = %q, want %q", got, Cancelled)
	}
}
