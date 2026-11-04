package clientrecord

import (
	"errors"

	"newmill-platform/internal/modules/clientrecord/clientapi"
)

// ErrInvalidTransition is the single error Transition returns for every move it
// refuses: a move that is not allowed, a status moving to itself, and any pair
// holding an unknown status. Its text names nothing about the record, so it is
// safe to log and safe to show.
var ErrInvalidTransition = errors.New("clientrecord: invalid status transition")

// transitions is the allow-list of status moves. Anything absent here is
// refused, so a new status added upstream is refused until it is listed.
var transitions = map[clientapi.Status]map[clientapi.Status]bool{
	clientapi.StatusActive: {
		clientapi.StatusDischarged: true,
		clientapi.StatusArchived:   true,
	},
	clientapi.StatusDischarged: {
		clientapi.StatusActive:   true,
		clientapi.StatusArchived: true,
	},
	clientapi.StatusArchived: {
		clientapi.StatusActive: true,
	},
}

// validStatus reports whether s is one of the three statuses a client record
// can hold. Anything else, including the empty status, is not valid. A
// function rather than a method because Status is clientapi.Status, defined
// outside this package.
func validStatus(s Status) bool {
	switch s {
	case clientapi.StatusActive, clientapi.StatusDischarged, clientapi.StatusArchived:
		return true
	default:
		return false
	}
}

// Transition returns nil when a move from one client status to another is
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
