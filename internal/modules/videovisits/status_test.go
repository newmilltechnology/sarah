package videovisits

import (
	"errors"
	"strings"
	"testing"
)

var allStatuses = []Status{Scheduled, Waiting, InProgress, Ended, Expired, Cancelled}

type pair struct{ from, to Status }

var allowedPairs = map[pair]bool{
	{Scheduled, Waiting}:    true,
	{Scheduled, InProgress}: true,
	{Scheduled, Expired}:    true,
	{Scheduled, Cancelled}:  true,
	{Waiting, InProgress}:   true,
	{Waiting, Expired}:      true,
	{Waiting, Cancelled}:    true,
	{InProgress, Ended}:     true,
}

func TestTransitionAllPairs(t *testing.T) {
	for _, from := range allStatuses {
		for _, to := range allStatuses {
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
}

func TestTransitionUnknownStatuses(t *testing.T) {
	for _, p := range []pair{{"", Waiting}, {Scheduled, ""}, {"open", Waiting}, {Scheduled, "SCHEDULED"}, {"x", "y"}} {
		if err := Transition(p.from, p.to); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition", p.from, p.to, err)
		}
	}
}

func TestTransitionErrorNamesNoStatus(t *testing.T) {
	msg := Transition(Ended, Waiting).Error()
	for _, s := range allStatuses {
		if strings.Contains(msg, string(s)) {
			t.Errorf("error text names status %q", s)
		}
	}
}

func TestFinal(t *testing.T) {
	for _, s := range allStatuses {
		want := s == Ended || s == Expired || s == Cancelled
		if s.Final() != want {
			t.Errorf("%q.Final() = %v, want %v", s, s.Final(), want)
		}
		if want {
			for _, to := range allStatuses {
				if Transition(s, to) == nil {
					t.Errorf("final %q moved to %q", s, to)
				}
			}
		}
	}
}
