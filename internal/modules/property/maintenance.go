package property

import (
	"errors"
	"time"

	"newmill-platform/internal/ids"
)

// Category is what kind of repair a request is.
type Category string

// The request categories.
const (
	Plumbing      Category = "plumbing"
	Electrical    Category = "electrical"
	HeatingCool   Category = "heating_cooling"
	Appliance     Category = "appliance"
	Structural    Category = "structural"
	Pest          Category = "pest"
	OtherCategory Category = "other"
)

func (c Category) valid() bool {
	switch c {
	case Plumbing, Electrical, HeatingCool, Appliance, Structural, Pest, OtherCategory:
		return true
	}
	return false
}

// Priority is how soon a request needs doing.
type Priority string

// The priorities.
const (
	Low    Priority = "low"
	Normal Priority = "normal"
	Urgent Priority = "urgent"
)

func (p Priority) valid() bool { return p == Low || p == Normal || p == Urgent }

// RequestStatus is where a maintenance request stands.
type RequestStatus string

// The statuses of a request.
const (
	Pending    RequestStatus = "pending"  // waiting for the administrator's approval
	Declined   RequestStatus = "declined" // refused, with a reason the resident sees
	Open       RequestStatus = "open"     // approved, not yet scheduled
	Scheduled  RequestStatus = "scheduled"
	InProgress RequestStatus = "in_progress"
	Done       RequestStatus = "done"
	Cancelled  RequestStatus = "cancelled"
)

func (s RequestStatus) valid() bool {
	switch s {
	case Pending, Declined, Open, Scheduled, InProgress, Done, Cancelled:
		return true
	}
	return false
}

// Closed reports whether s is final.
func (s RequestStatus) Closed() bool { return s == Done || s == Cancelled || s == Declined }

// ErrInvalidRequestTransition is the single error RequestTransition returns.
var ErrInvalidRequestTransition = errors.New("property: invalid request status transition")

var requestMoves = map[RequestStatus]map[RequestStatus]bool{
	Pending:    {Open: true, Declined: true, Cancelled: true},
	Open:       {Scheduled: true, InProgress: true, Done: true, Cancelled: true},
	Scheduled:  {Open: true, InProgress: true, Done: true, Cancelled: true},
	InProgress: {Scheduled: true, Done: true},
}

// RequestTransition allows:
//
//	pending     -> open (approved), declined, cancelled
//	open        -> scheduled, in_progress, done, cancelled
//	scheduled   -> open, in_progress, done, cancelled
//	in_progress -> scheduled, done
//
// Declined, done and cancelled are final.
func RequestTransition(from, to RequestStatus) error {
	if !requestMoves[from][to] {
		return ErrInvalidRequestTransition
	}
	return nil
}

// Request is a maintenance request on a unit. P1: it may name a resident and
// their home. Summary and Details describe the repair, never a person's
// health or anything beyond what the repair needs.
type Request struct {
	ID           string // uuid
	TenantID     string // uuid
	UnitID       string // uuid
	ResidentID   string // uuid, may be empty
	Category     Category
	Priority     Priority
	Summary      string // 1 to 200 characters
	Details      string // up to 2,000 characters, may be empty
	Status       RequestStatus
	ScheduledFor *time.Time // set with scheduled
	ClosedAt     *time.Time // set with declined, done or cancelled
	// Emergency requests skip approval: they start open.
	Emergency bool
	// The one assigned to do the work: a staff user (a maintenance tech or
	// the administrator) or an approved vendor, never both. Empty while
	// pending.
	AssigneeUserID   string // uuid
	AssigneeVendorID string // uuid
	// DeclineReason is set exactly when declined, 1 to 500 characters; the
	// resident sees it.
	DeclineReason string
	Synthetic     bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Validate checks r. Its error names the field, never its value.
func (r Request) Validate() error {
	switch {
	case !ids.IsUUID(r.ID):
		return fieldErr("id")
	case !ids.IsUUID(r.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(r.UnitID):
		return fieldErr("unit_id")
	case r.ResidentID != "" && !ids.IsUUID(r.ResidentID):
		return fieldErr("resident_id")
	case !r.Category.valid():
		return fieldErr("category")
	case !r.Priority.valid():
		return fieldErr("priority")
	case !text(r.Summary, 1, 200):
		return fieldErr("summary")
	case !longText(r.Details, 2000):
		return fieldErr("details")
	case !r.Status.valid():
		return fieldErr("status")
	case r.AssigneeUserID != "" && !ids.IsUUID(r.AssigneeUserID):
		return fieldErr("assignee_user_id")
	case r.AssigneeVendorID != "" && !ids.IsUUID(r.AssigneeVendorID):
		return fieldErr("assignee_vendor_id")
	case r.AssigneeUserID != "" && r.AssigneeVendorID != "":
		return fieldErr("assignee")
	case r.Status == Pending && (r.AssigneeUserID != "" || r.AssigneeVendorID != "" || r.Emergency):
		return fieldErr("status")
	case (r.Status == Declined) != (r.DeclineReason != ""):
		return fieldErr("decline_reason")
	case r.DeclineReason != "" && !text(r.DeclineReason, 1, 500):
		return fieldErr("decline_reason")
	case (r.Status == Scheduled) != (r.ScheduledFor != nil):
		return fieldErr("scheduled_for")
	case r.Status.Closed() != (r.ClosedAt != nil):
		return fieldErr("closed_at")
	case !r.Synthetic:
		return fieldErr("synthetic")
	case r.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// Assigned reports whether someone is assigned to do the work.
func (r Request) Assigned() bool { return r.AssigneeUserID != "" || r.AssigneeVendorID != "" }
