package customers

import (
	"errors"

	"newmill-platform/internal/modules/customers/custapi"
)

// ErrInvalidTransition is the single error Transition returns for every move it
// refuses: a move that is not allowed, a status moving to itself, and any pair
// holding an unknown status. Its text names nothing about the record, so it is
// safe to log and safe to show.
var ErrInvalidTransition = errors.New("customers: invalid status transition")

// transitions is the allow-list of status moves. Anything absent here is
// refused, so a new status added upstream is refused until it is listed.
var transitions = map[custapi.Status]map[custapi.Status]bool{
	custapi.StatusActive: {
		custapi.StatusDischarged: true,
		custapi.StatusArchived:   true,
	},
	custapi.StatusDischarged: {
		custapi.StatusActive:   true,
		custapi.StatusArchived: true,
	},
	custapi.StatusArchived: {
		custapi.StatusActive: true,
	},
}

// validStatus reports whether s is one of the three statuses a customer record
// can hold. Anything else, including the empty status, is not valid. A
// function rather than a method because Status is custapi.Status, defined
// outside this package.
func validStatus(s Status) bool {
	switch s {
	case custapi.StatusActive, custapi.StatusDischarged, custapi.StatusArchived:
		return true
	default:
		return false
	}
}

// Transition returns nil when a move from one customer status to another is
// allowed and ErrInvalidTransition when it is not. The allowed moves are:
//
//	active     -> discharged, archived
//	discharged -> active (reactivate), archived
//	archived   -> active (reactivate)
//
// Every other pair is refused, including a status moving to itself and any pair
// holding an unknown or empty status.
//
// There is no move to a deleted state because records are never deleted:
// archiving closes a record and keeps it for the retention period, and an
// archived record can be reactivated. The error never repeats the statuses.
func Transition(from, to Status) error {
	if !validStatus(from) || !validStatus(to) {
		return ErrInvalidTransition
	}
	if !transitions[from][to] {
		return ErrInvalidTransition
	}
	return nil
}
