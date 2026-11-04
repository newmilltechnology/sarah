package clientrecord

import (
	"errors"
	"strings"
	"testing"
)

var allStatuses = []Status{StatusActive, StatusDischarged, StatusArchived}

// allowedTransitions is written out again here, apart from the package's own
// allow-list, so a change to it has to be made twice.
var allowedTransitions = map[Status][]Status{
	StatusActive:     {StatusDischarged, StatusArchived},
	StatusDischarged: {StatusActive, StatusArchived},
	StatusArchived:   {StatusActive},
}

func isAllowed(from, to Status) bool {
	for _, s := range allowedTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

func TestTransitionsAllowed(t *testing.T) {
	pairs := [][2]Status{
		{StatusActive, StatusDischarged},
		{StatusActive, StatusArchived},
		{StatusDischarged, StatusActive},
		{StatusDischarged, StatusArchived},
		{StatusArchived, StatusActive},
	}
	for _, p := range pairs {
		if err := Transition(p[0], p[1]); err != nil {
			t.Errorf("Transition(%q, %q) = %v, want nil", p[0], p[1], err)
		}
	}
}

func TestEveryPairOfKnownStatuses(t *testing.T) {
	for _, from := range allStatuses {
		for _, to := range allStatuses {
			err := Transition(from, to)
			if isAllowed(from, to) {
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

func TestTransitionsRefuseUnknownStatuses(t *testing.T) {
	unknown := []Status{"", "suspended", "Active", "ACTIVE", "archived "}
	others := append(append([]Status{}, allStatuses...), unknown...)
	for _, from := range unknown {
		for _, to := range others {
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

func TestTransitionErrorCarriesNoStatus(t *testing.T) {
	err := Transition(Status("SYNTH-from"), Status("SYNTH-to"))
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Transition with unknown statuses = %v, want ErrInvalidTransition", err)
	}
	for _, bad := range []string{"SYNTH-from", "SYNTH-to"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("Transition error text %q leaks a status value %q", err.Error(), bad)
		}
	}
}
