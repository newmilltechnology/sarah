package videovisits

import "errors"

// Status is the lifecycle status of a Visit.
type Status string

// The statuses a visit can hold.
const (
	Scheduled  Status = "scheduled"
	Waiting    Status = "waiting"
	InProgress Status = "in_progress"
	Ended      Status = "ended"
	Expired    Status = "expired"
	Cancelled  Status = "cancelled"
)

// ErrInvalidTransition is the single error returned by Transition, for every
// move that is not allowed. It never names the statuses.
var ErrInvalidTransition = errors.New("videovisits: invalid status transition")

// transitions is the allow-list. Ended, Expired and Cancelled are absent on
// purpose: they are final.
var transitions = map[Status]map[Status]bool{
	Scheduled:  {Waiting: true, InProgress: true, Expired: true, Cancelled: true},
	Waiting:    {InProgress: true, Expired: true, Cancelled: true},
	InProgress: {Ended: true},
}

func (s Status) valid() bool {
	switch s {
	case Scheduled, Waiting, InProgress, Ended, Expired, Cancelled:
		return true
	default:
		return false
	}
}

// Final reports whether no move out of s is allowed.
func (s Status) Final() bool { return s == Ended || s == Expired || s == Cancelled }

// Transition returns nil when a move is allowed and ErrInvalidTransition when
// it is not. The allowed moves are:
//
//	scheduled   -> waiting, in_progress, expired, cancelled
//	waiting     -> in_progress, expired, cancelled
//	in_progress -> ended
//
// Ended, expired and cancelled are final. A status to itself and any pair with
// an unknown status are refused.
func Transition(from, to Status) error {
	if !from.valid() || !to.valid() || !transitions[from][to] {
		return ErrInvalidTransition
	}
	return nil
}
