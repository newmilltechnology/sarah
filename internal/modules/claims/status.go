package claims

import "errors"

// Status is the lifecycle status of a Claim.
type Status string

// The statuses a claim can hold.
const (
	StatusDraft         Status = "draft"
	StatusReady         Status = "ready"
	StatusSubmitted     Status = "submitted"
	StatusAccepted      Status = "accepted"
	StatusRejected      Status = "rejected"
	StatusPaid          Status = "paid"
	StatusPartiallyPaid Status = "partially_paid"
	StatusDenied        Status = "denied"
)

// Statuses returns every status in lifecycle order. The caller gets a fresh
// slice.
func Statuses() []Status {
	return []Status{StatusDraft, StatusReady, StatusSubmitted, StatusAccepted,
		StatusRejected, StatusPaid, StatusPartiallyPaid, StatusDenied}
}

// ErrInvalidTransition is the single error Transition returns for every move
// it refuses. Its text names nothing about the claim.
var ErrInvalidTransition = errors.New("claims: invalid status transition")

// transitions is the allow-list. Anything absent is refused; paid,
// partially_paid and denied are final (a correction is a new claim with
// frequency replacement or void).
var transitions = map[Status]map[Status]bool{
	StatusDraft:     {StatusReady: true},
	StatusReady:     {StatusDraft: true, StatusSubmitted: true},
	StatusSubmitted: {StatusAccepted: true, StatusRejected: true},
	StatusAccepted:  {StatusPaid: true, StatusPartiallyPaid: true, StatusDenied: true},
	StatusRejected:  {StatusDraft: true},
}

// Valid reports whether s is one of the eight known statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusReady, StatusSubmitted, StatusAccepted,
		StatusRejected, StatusPaid, StatusPartiallyPaid, StatusDenied:
		return true
	default:
		return false
	}
}

// Editable reports whether a claim in status s may have its content changed.
// Only a draft may.
func (s Status) Editable() bool { return s == StatusDraft }

// Transition returns nil when a move between two claim statuses is allowed
// and ErrInvalidTransition when it is not. The allowed moves are:
//
//	draft     -> ready
//	ready     -> draft (back to editing), submitted
//	submitted -> accepted, rejected      (from the 999 / 277CA)
//	accepted  -> paid, partially_paid, denied (from the 835)
//	rejected  -> draft (correct and send again)
//
// paid, partially_paid and denied are final. Every other pair, a status
// moving to itself and any pair holding an unknown status are refused.
func Transition(from, to Status) error {
	if !from.Valid() || !to.Valid() || !transitions[from][to] {
		return ErrInvalidTransition
	}
	return nil
}
