package scheduling

import (
	"errors"
	"time"
)

// Status is the lifecycle status of an Appointment.
type Status string

// The statuses an appointment can hold.
const (
	Booked        Status = "booked"
	Confirmed     Status = "confirmed"
	Cancelled     Status = "cancelled"
	LateCancelled Status = "late_cancelled"
	NoShow        Status = "no_show"
	Attended      Status = "attended"
)

// ErrInvalidTransition is the single error returned by Transition. It covers
// every move that is not allowed: a move out of a final status, a move to a
// status already held, and any pair involving an unknown status.
var ErrInvalidTransition = errors.New("scheduling: invalid status transition")

// transitions is the allow-list. Anything not listed here is refused, and
// Cancelled, LateCancelled, NoShow and Attended are absent on purpose: they
// are final.
var transitions = map[Status]map[Status]bool{
	Booked: {
		Confirmed:     true,
		Cancelled:     true,
		LateCancelled: true,
		NoShow:        true,
		Attended:      true,
	},
	Confirmed: {
		Cancelled:     true,
		LateCancelled: true,
		NoShow:        true,
		Attended:      true,
	},
}

// valid reports whether s is one of the six known statuses.
func (s Status) valid() bool {
	switch s {
	case Booked, Confirmed, Cancelled, LateCancelled, NoShow, Attended:
		return true
	default:
		return false
	}
}

// Transition returns nil when a move from one status to another is allowed and
// ErrInvalidTransition when it is not. The allowed moves are:
//
//	booked    -> confirmed, cancelled, late_cancelled, no_show, attended
//	confirmed -> cancelled, late_cancelled, no_show, attended
//
// Cancelled, late_cancelled, no_show and attended are final. Every other pair,
// including a status moving to itself, and any pair holding an unknown status,
// is refused. The error never repeats the statuses.
func Transition(from, to Status) error {
	if !from.valid() || !to.valid() {
		return ErrInvalidTransition
	}
	if !transitions[from][to] {
		return ErrInvalidTransition
	}
	return nil
}

// CancelStatus returns the status to record when an appointment starting at
// start is cancelled at now. A cancellation is late when now falls inside the
// window before start, or at or after start: then CancelStatus returns
// LateCancelled, otherwise Cancelled.
//
// The boundary belongs to the late side: now exactly window before start is
// LateCancelled. Times are compared as instants, so their time zones do not
// matter. A negative window is treated as zero, which makes any cancellation
// at or after start late and any cancellation before start not late.
func CancelStatus(start, now time.Time, window time.Duration) Status {
	if window < 0 {
		window = 0
	}
	if !now.Before(start.Add(-window)) {
		return LateCancelled
	}
	return Cancelled
}
