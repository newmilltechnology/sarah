package tasks

import (
	"errors"
	"time"

	"newmill-platform/internal/ids"
)

// Status is where a work item stands.
type Status string

// The statuses.
const (
	Pending    Status = "pending"  // waiting for an administrator's approval
	Declined   Status = "declined" // refused, with a reason the requester sees
	Open       Status = "open"     // approved, not yet scheduled
	Scheduled  Status = "scheduled"
	InProgress Status = "in_progress"
	Done       Status = "done"
	Cancelled  Status = "cancelled"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case Pending, Declined, Open, Scheduled, InProgress, Done, Cancelled:
		return true
	}
	return false
}

// Final reports whether s is final: declined, done or cancelled.
func (s Status) Final() bool { return s == Done || s == Cancelled || s == Declined }

// ErrInvalidTransition is the single error Transition returns.
var ErrInvalidTransition = errors.New("tasks: invalid status transition")

var moves = map[Status]map[Status]bool{
	Pending:    {Open: true, Declined: true, Cancelled: true},
	Open:       {Scheduled: true, InProgress: true, Done: true, Cancelled: true},
	Scheduled:  {Open: true, InProgress: true, Done: true, Cancelled: true},
	InProgress: {Scheduled: true, Done: true},
}

// Transition allows:
//
//	pending     -> open (approved), declined, cancelled
//	open        -> scheduled, in_progress, done, cancelled
//	scheduled   -> open, in_progress, done, cancelled
//	in_progress -> scheduled, done
//
// Declined, done and cancelled are final.
func Transition(from, to Status) error {
	if !moves[from][to] {
		return ErrInvalidTransition
	}
	return nil
}

// Priority is how soon an item needs doing.
type Priority string

// The priorities.
const (
	Low    Priority = "low"
	Normal Priority = "normal"
	Urgent Priority = "urgent"
)

// Valid reports whether p is a known priority.
func (p Priority) Valid() bool { return p == Low || p == Normal || p == Urgent }

// RequesterKind says what kind of person asked for an item.
type RequesterKind string

// The requester kinds: a customer of the business (through a layer's
// portal), or a staff user.
const (
	RequesterCustomer RequesterKind = "customer"
	RequesterUser     RequesterKind = "user"
)

// Valid reports whether k is a known requester kind.
func (k RequesterKind) Valid() bool { return k == RequesterCustomer || k == RequesterUser }

// Requester is who asked for an item. A customer id is the customers
// module's id, checked by the calling module, never a foreign key.
type Requester struct {
	Kind RequesterKind
	ID   string
}

// Valid reports whether r is well formed.
func (r Requester) Valid() bool { return r.Kind.Valid() && ValidOwnerID(r.ID) }

// Item is one work item. Its data class is its owner type's class. Title
// and Details describe the work, never a person's health or anything beyond
// what the work needs.
type Item struct {
	ID        string // uuid
	TenantID  string // uuid
	OwnerType string // a registered owner type, such as "property.unit"
	OwnerID   string // that owner's record id
	Category  string // one of the owner type's categories, or ""
	Title     string // 1 to 200 characters
	Details   string // up to 2,000 characters
	Priority  Priority
	// Emergency items skip approval: they start open.
	Emergency bool
	Status    Status
	DueAt     *time.Time // optional on any status
	// ScheduledFor is set exactly while scheduled.
	ScheduledFor *time.Time
	// ClosedAt is set exactly while final.
	ClosedAt *time.Time
	// The one assigned: a staff user or an approved vendor, never both;
	// neither while pending.
	AssigneeUserID   string
	AssigneeVendorID string
	// Requester is optional: who asked.
	Requester Requester
	// DeclineReason is set exactly when declined, 1 to 500 characters; the
	// requester sees it.
	DeclineReason string
	CreatedBy     string // uuid of the staff user, "" when a requester or job made it
	Synthetic     bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Assigned reports whether someone is assigned.
func (it Item) Assigned() bool { return it.AssigneeUserID != "" || it.AssigneeVendorID != "" }

// Validate checks it. Its error names the field, never its value.
func (it Item) Validate() error {
	switch {
	case !ids.IsUUID(it.ID):
		return fieldErr("id")
	case !ids.IsUUID(it.TenantID):
		return fieldErr("tenant_id")
	case !ValidOwnerType(it.OwnerType):
		return fieldErr("owner_type")
	case !ValidOwnerID(it.OwnerID):
		return fieldErr("owner_id")
	case it.Category != "" && !ValidCategory(it.Category):
		return fieldErr("category")
	case !text(it.Title, 1, 200):
		return fieldErr("title")
	case !text(it.Details, 0, 2000):
		return fieldErr("details")
	case !it.Priority.Valid():
		return fieldErr("priority")
	case !it.Status.Valid():
		return fieldErr("status")
	case it.AssigneeUserID != "" && !ids.IsUUID(it.AssigneeUserID):
		return fieldErr("assignee_user_id")
	case it.AssigneeVendorID != "" && !ids.IsUUID(it.AssigneeVendorID):
		return fieldErr("assignee_vendor_id")
	case it.AssigneeUserID != "" && it.AssigneeVendorID != "":
		return fieldErr("assignee")
	case it.Status == Pending && (it.Assigned() || it.Emergency):
		return fieldErr("status")
	case (it.Requester != Requester{}) && !it.Requester.Valid():
		return fieldErr("requester")
	case (it.Status == Declined) != (it.DeclineReason != ""):
		return fieldErr("decline_reason")
	case it.DeclineReason != "" && !text(it.DeclineReason, 1, 500):
		return fieldErr("decline_reason")
	case (it.Status == Scheduled) != (it.ScheduledFor != nil):
		return fieldErr("scheduled_for")
	case it.Status.Final() != (it.ClosedAt != nil):
		return fieldErr("closed_at")
	case it.CreatedBy != "" && !ids.IsUUID(it.CreatedBy):
		return fieldErr("created_by")
	case !it.Synthetic:
		return fieldErr("synthetic")
	case it.CreatedAt.IsZero() || it.UpdatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// Comment is a note on an item, by a staff user or by the requester.
// Shared comments are shown to the requester; others stay with staff and
// the assignee. An erased comment keeps who and when, with its body
// replaced by ErasedBody.
type Comment struct {
	ID           string // uuid
	TenantID     string // uuid
	ItemID       string // uuid
	AuthorUserID string // uuid, or "" when the requester wrote it
	// AuthorRequester is set exactly when AuthorUserID is empty.
	AuthorRequester Requester
	Body            string // 1 to 2,000 characters
	Shared          bool
	ErasedAt        *time.Time
	Synthetic       bool
	CreatedAt       time.Time
}

// ErasedBody is an erased comment's body.
const ErasedBody = "Erased"

// Validate checks c. Its error names the field, never its value.
func (c Comment) Validate() error {
	switch {
	case !ids.IsUUID(c.ID):
		return fieldErr("id")
	case !ids.IsUUID(c.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(c.ItemID):
		return fieldErr("item_id")
	case c.AuthorUserID != "" && !ids.IsUUID(c.AuthorUserID):
		return fieldErr("author_user_id")
	case (c.AuthorUserID == "") == (c.AuthorRequester == Requester{}):
		return fieldErr("author")
	case (c.AuthorRequester != Requester{}) && !c.AuthorRequester.Valid():
		return fieldErr("author")
	case (c.AuthorRequester != Requester{}) && !c.Shared:
		return fieldErr("shared")
	case !text(c.Body, 1, 2000):
		return fieldErr("body")
	case c.ErasedAt != nil && c.Body != ErasedBody:
		return fieldErr("body")
	case !c.Synthetic:
		return fieldErr("synthetic")
	case c.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}
