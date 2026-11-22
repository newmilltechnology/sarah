package portal

import (
	"context"
	"time"
)

// LinkStore keeps links. Every method is scoped to one clinic: a link of
// another clinic is ErrNotFound.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type LinkStore interface {
	// InsertLink saves a link that passes CheckLink.
	InsertLink(ctx context.Context, l Link) error
	// LinkByTokenHash returns the clinic's link with that token hash.
	LinkByTokenHash(ctx context.Context, tenantID string, hash []byte) (Link, error)
	// LinkByID returns the clinic's link with that id.
	LinkByID(ctx context.Context, tenantID, id string) (Link, error)
	// LinksForClient returns the clinic's links for the client, oldest
	// first.
	LinksForClient(ctx context.Context, tenantID, clientID string) ([]Link, error)
	// RecordFailedCheck counts one wrong answer on a link that is unused,
	// unlocked, unrevoked and unexpired at now, atomically, and locks it at
	// now when the count reaches lockAt. It returns the new count and
	// whether this call locked it. A link that is not usable is
	// ErrLinkUnusable and nothing changes.
	RecordFailedCheck(ctx context.Context, tenantID, id string, now time.Time, lockAt int) (failed int, locked bool, err error)
	// UseLink marks a link used at now, exactly once, atomically: only a
	// link that is unused, unlocked, unrevoked and unexpired at now. Any
	// other is ErrLinkUnusable.
	UseLink(ctx context.Context, tenantID, id string, now time.Time) error
	// RevokeLink revokes a link at now. Revoking a revoked link changes
	// nothing and is not an error.
	RevokeLink(ctx context.Context, tenantID, id string, now time.Time) error
}

// FormStore keeps form definitions. A saved form never changes.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type FormStore interface {
	// InsertForm saves a form that passes CheckForm. A second form with the
	// same clinic, name and version, or the same id, is ErrDuplicate.
	InsertForm(ctx context.Context, f Form) error
	// FormByID returns the clinic's form with that id.
	FormByID(ctx context.Context, tenantID, id string) (Form, error)
	// Forms returns every form of the clinic, by name then version.
	Forms(ctx context.Context, tenantID string) ([]Form, error)
}

// SubmissionStore keeps submissions, sealed.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type SubmissionStore interface {
	// Submit uses the submission's link at SubmittedAt and saves the
	// submission, all or nothing. The link must be the clinic's, for the
	// submission's client and for intake, and usable (else ErrLinkUnusable);
	// the form must be the clinic's at the submission's version (else
	// ErrNotFound). One submission per link.
	Submit(ctx context.Context, s Submission) error
	// SubmissionByID returns the clinic's submission with its answers opened.
	SubmissionByID(ctx context.Context, tenantID, id string) (Submission, error)
	// SubmissionsForClient returns the client's submissions, oldest first,
	// answers opened.
	SubmissionsForClient(ctx context.Context, tenantID, clientID string) ([]Submission, error)
}

// BookingStore keeps booking requests, the requester sealed.
type BookingStore interface {
	// InsertBookingRequest saves a request that passes CheckBookingRequest.
	InsertBookingRequest(ctx context.Context, b BookingRequest) error
	// BookingRequestByID returns the business's request.
	BookingRequestByID(ctx context.Context, tenantID, id string) (BookingRequest, error)
	// BookingRequests returns the business's requests with status, oldest
	// first; an empty status returns all of them.
	BookingRequests(ctx context.Context, tenantID, status string) ([]BookingRequest, error)
	// DecideBookingRequest moves a pending request to confirmed or
	// declined, atomically, recording who and when, and for a confirmation
	// the appointment it booked (required then, empty otherwise, else
	// ErrInvalid). Any other change is ErrBadTransition.
	DecideBookingRequest(ctx context.Context, tenantID, id, status, decidedBy, appointmentID string, at time.Time) error
}

// Store is everything the portal keeps. Implementations must be safe for
// concurrent use.
type Store interface {
	LinkStore
	FormStore
	SubmissionStore
	BookingStore
}

// validStatus reports a known status, or the empty "all" filter when
// allowEmpty.
func validStatus(s string, allowEmpty bool) bool {
	switch s {
	case StatusPending, StatusConfirmed, StatusDeclined:
		return true
	case "":
		return allowEmpty
	}
	return false
}

// ValidStatusFilter reports whether s is a status or empty, for stores.
func ValidStatusFilter(s string) bool { return validStatus(s, true) }
