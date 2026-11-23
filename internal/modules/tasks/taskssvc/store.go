// Package taskssvc is the tasks module's service: work items on any owner,
// their comments, approved vendors and their members, the assignee's own
// view, and the calls a layer's portal makes for a requester. Each staff
// call runs the core's decision (internal/guard) with the owner type's data
// class, then the owning module's own rule, and is audited by id only.
package taskssvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/modules/tasks"
)

// Errors a Store returns.
var (
	ErrNotFound  = errors.New("taskssvc: not found")
	ErrDuplicate = errors.New("taskssvc: duplicate")
	// ErrConflict is an update whose stored status is no longer the one
	// the change started from.
	ErrConflict = errors.New("taskssvc: conflicts with the current state")
)

// MaxList bounds one list.
const MaxList = 500

// Filter selects work items. OwnerType is required by the service; the
// store treats an empty field as "any".
type Filter struct {
	OwnerType        string
	OwnerID          string
	Statuses         []tasks.Status
	OpenOnly         bool // not final
	AssigneeUserID   string
	AssigneeVendorID string
	Requester        tasks.Requester
	DueBefore        *time.Time
	// OldestFirst orders by creation time ascending; the default is newest
	// first.
	OldestFirst bool
	Limit       int // 1 to MaxList; 0 is MaxList
}

// Store keeps the module's records. Every call names its tenant, and an
// implementation never returns or changes another tenant's rows. by is the
// acting user's id, empty for a requester or a job. Nothing is deleted.
type Store interface {
	InsertItem(ctx context.Context, it tasks.Item) error
	GetItem(ctx context.Context, tenantID, id string) (tasks.Item, error)
	// UpdateItem saves the status, times, priority, details, due date,
	// assignee and decline reason only when the stored status is still
	// from; otherwise ErrConflict.
	UpdateItem(ctx context.Context, it tasks.Item, from tasks.Status) error
	ListItems(ctx context.Context, tenantID string, f Filter) ([]tasks.Item, error)
	// StaffAssignable reports whether userID is an enabled user of the
	// tenant who may be assigned work directly: any role but vendor.
	StaffAssignable(ctx context.Context, tenantID, userID string) (bool, error)

	InsertComment(ctx context.Context, c tasks.Comment) error
	// ListComments returns an item's comments oldest first; shared ones
	// only when sharedOnly.
	ListComments(ctx context.Context, tenantID, itemID string, sharedOnly bool) ([]tasks.Comment, error)

	InsertVendor(ctx context.Context, v tasks.Vendor, by string) error
	// UpdateVendor saves name, trade, phone, email and archived.
	UpdateVendor(ctx context.Context, v tasks.Vendor) error
	GetVendor(ctx context.Context, tenantID, id string) (tasks.Vendor, error)
	ListVendors(ctx context.Context, tenantID string) ([]tasks.Vendor, error)
	// AddVendorMember links an enabled vendor-role user of the tenant to a
	// vendor: ErrNotFound when the user is not one, ErrDuplicate when they
	// already work for a vendor.
	AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error
	RemoveVendorMember(ctx context.Context, tenantID, userID string) error
	// VendorOf is the vendor a user currently works for, or ErrNotFound.
	VendorOf(ctx context.Context, tenantID, userID string) (string, error)
	ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error)

	// EraseRequester removes the requester from every item that names r
	// and erases the comments r wrote, at once. It returns how many items
	// and comments it changed.
	EraseRequester(ctx context.Context, tenantID string, r tasks.Requester, at time.Time) (items, comments int, err error)
}
