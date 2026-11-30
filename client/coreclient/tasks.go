//go:build !assembly || m_tasks

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The tasks and work orders staff calls (/v1/tasks/...). The server mounts
// them when it carries the tasks module; when it does not, they answer 404.
// Titles, details and comments are record content: the window shows them
// and keeps them nowhere.

// TaskOwner is a kind of record work items attach to, as this build
// registers it.
type TaskOwner struct {
	Type       string   `json:"type"`
	Label      string   `json:"label"`
	Categories []string `json:"categories"`
	Approval   bool     `json:"approval"`
}

// TaskItem is a work item as staff see it.
type TaskItem struct {
	ID               string     `json:"id"`
	OwnerType        string     `json:"owner_type"`
	OwnerID          string     `json:"owner_id"`
	Category         string     `json:"category"`
	Title            string     `json:"title"`
	Details          string     `json:"details"`
	Priority         string     `json:"priority"`
	Emergency        bool       `json:"emergency"`
	Status           string     `json:"status"`
	DueAt            *time.Time `json:"due_at,omitempty"`
	ScheduledFor     *time.Time `json:"scheduled_for,omitempty"`
	ClosedAt         *time.Time `json:"closed_at,omitempty"`
	AssigneeUserID   string     `json:"assignee_user_id,omitempty"`
	AssigneeVendorID string     `json:"assignee_vendor_id,omitempty"`
	RequesterKind    string     `json:"requester_kind,omitempty"`
	RequesterID      string     `json:"requester_id,omitempty"`
	DeclineReason    string     `json:"decline_reason,omitempty"`
	CreatedBy        string     `json:"created_by,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// TaskComment is a comment on a work item, as staff see it.
type TaskComment struct {
	ID           string     `json:"id"`
	AuthorUserID string     `json:"author_user_id,omitempty"`
	ByRequester  bool       `json:"by_requester"`
	Body         string     `json:"body"`
	Shared       bool       `json:"shared"`
	ErasedAt     *time.Time `json:"erased_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// TaskVendor is an approved outside vendor.
type TaskVendor struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Trade     string    `json:"trade"`
	Phone     string    `json:"phone"`
	Email     string    `json:"email"`
	Archived  bool      `json:"archived"`
	CreatedAt time.Time `json:"created_at"`
}

// TaskVendorInput is a vendor's details as staff enter them.
type TaskVendorInput struct {
	Name     string `json:"name"`
	Trade    string `json:"trade"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Archived bool   `json:"archived"`
}

// TaskMove is a status change with the fields that may change with it.
type TaskMove struct {
	To           string     `json:"to"`
	ScheduledFor *time.Time `json:"scheduled_for,omitempty"`
	Priority     string     `json:"priority,omitempty"`
	DueAt        *time.Time `json:"due_at,omitempty"`
	ClearDue     bool       `json:"clear_due,omitempty"`
}

// TaskAssigned is a work item as its assignee sees it: where the work is,
// never who asked for it.
type TaskAssigned struct {
	ID           string     `json:"id"`
	OwnerType    string     `json:"owner_type"`
	Category     string     `json:"category"`
	Title        string     `json:"title"`
	Details      string     `json:"details"`
	Priority     string     `json:"priority"`
	Emergency    bool       `json:"emergency"`
	Status       string     `json:"status"`
	DueAt        *time.Time `json:"due_at,omitempty"`
	ScheduledFor *time.Time `json:"scheduled_for,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	PlaceLabel   string     `json:"place_label"`
	Street       string     `json:"street"`
	City         string     `json:"city"`
	Region       string     `json:"region,omitempty"`
	PostalCode   string     `json:"postal_code,omitempty"`
	AssignedToMe bool       `json:"assigned_to_me"`
}

// TaskAssignedComment is a comment as an assignee sees it.
type TaskAssignedComment struct {
	ID          string    `json:"id"`
	ByRequester bool      `json:"by_requester"`
	ByMe        bool      `json:"by_me"`
	Body        string    `json:"body"`
	Shared      bool      `json:"shared"`
	CreatedAt   time.Time `json:"created_at"`
}

func taskPath(parts ...string) string {
	p := "/v1/tasks"
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// TaskOwners lists the owner types this build registers.
func (c *Client) TaskOwners(ctx context.Context) ([]TaskOwner, error) {
	var out struct {
		Owners []TaskOwner `json:"owners"`
	}
	return out.Owners, c.call(ctx, http.MethodGet, taskPath("owners"), nil, nil, &out)
}

// TaskItems lists the work items on one owner type, newest first; openOnly
// leaves out declined, done and cancelled items.
func (c *Client) TaskItems(ctx context.Context, ownerType string, openOnly bool) ([]TaskItem, error) {
	q := url.Values{"owner_type": {ownerType}}
	if openOnly {
		q.Set("open", "1")
	}
	var out struct {
		Items []TaskItem `json:"items"`
	}
	return out.Items, c.call(ctx, http.MethodGet, taskPath("items")+"?"+q.Encode(), nil, nil, &out)
}

// TaskItem reads one work item.
func (c *Client) TaskItem(ctx context.Context, id string) (TaskItem, error) {
	var out TaskItem
	return out, c.call(ctx, http.MethodGet, taskPath("items", id), nil, nil, &out)
}

// MoveTask changes a work item's status.
func (c *Client) MoveTask(ctx context.Context, id string, m TaskMove) (TaskItem, error) {
	var out TaskItem
	return out, c.call(ctx, http.MethodPost, taskPath("items", id, "move"), m, nil, &out)
}

// ApproveTask approves a pending item, optionally assigning it. Admin only.
func (c *Client) ApproveTask(ctx context.Context, id, userID, vendorID string) (TaskItem, error) {
	var out TaskItem
	return out, c.call(ctx, http.MethodPost, taskPath("items", id, "approve"),
		map[string]string{"user_id": userID, "vendor_id": vendorID}, nil, &out)
}

// AssignTask gives an approved item to a staff member, a vendor or no one.
// Admin only.
func (c *Client) AssignTask(ctx context.Context, id, userID, vendorID string) (TaskItem, error) {
	var out TaskItem
	return out, c.call(ctx, http.MethodPost, taskPath("items", id, "assign"),
		map[string]string{"user_id": userID, "vendor_id": vendorID}, nil, &out)
}

// DeclineTask refuses a pending item with a reason the requester sees.
// Admin only.
func (c *Client) DeclineTask(ctx context.Context, id, reason string) (TaskItem, error) {
	var out TaskItem
	return out, c.call(ctx, http.MethodPost, taskPath("items", id, "decline"), map[string]string{"reason": reason}, nil, &out)
}

// TaskComments lists an item's comments, oldest first.
func (c *Client) TaskComments(ctx context.Context, id string) ([]TaskComment, error) {
	var out struct {
		Comments []TaskComment `json:"comments"`
	}
	return out.Comments, c.call(ctx, http.MethodGet, taskPath("items", id, "comments"), nil, nil, &out)
}

// AddTaskComment adds a staff comment; shared shows it to the requester.
func (c *Client) AddTaskComment(ctx context.Context, id, body string, shared bool) error {
	in := struct {
		Body   string `json:"body"`
		Shared bool   `json:"shared"`
	}{body, shared}
	return c.call(ctx, http.MethodPost, taskPath("items", id, "comments"), in, nil, nil)
}

// TaskVendors lists the approved vendors, archived ones included.
func (c *Client) TaskVendors(ctx context.Context) ([]TaskVendor, error) {
	var out struct {
		Vendors []TaskVendor `json:"vendors"`
	}
	return out.Vendors, c.call(ctx, http.MethodGet, taskPath("vendors"), nil, nil, &out)
}

// CreateTaskVendor adds a vendor. Admin only.
func (c *Client) CreateTaskVendor(ctx context.Context, in TaskVendorInput) (TaskVendor, error) {
	in.Archived = false
	var out TaskVendor
	return out, c.call(ctx, http.MethodPost, taskPath("vendors"), in, nil, &out)
}

// UpdateTaskVendor changes a vendor's details and archived flag. Admin only.
func (c *Client) UpdateTaskVendor(ctx context.Context, id string, in TaskVendorInput) (TaskVendor, error) {
	var out TaskVendor
	return out, c.call(ctx, http.MethodPost, taskPath("vendors", id), in, nil, &out)
}

// TaskVendorMembers lists the user ids linked to a vendor. Admin only.
func (c *Client) TaskVendorMembers(ctx context.Context, vendorID string) ([]string, error) {
	var out struct {
		UserIDs []string `json:"user_ids"`
	}
	return out.UserIDs, c.call(ctx, http.MethodGet, taskPath("vendors", vendorID, "members"), nil, nil, &out)
}

// AddTaskVendorMember links a vendor-role user to a vendor. Admin only.
func (c *Client) AddTaskVendorMember(ctx context.Context, vendorID, userID string) error {
	return c.call(ctx, http.MethodPost, taskPath("vendors", vendorID, "members"), map[string]string{"user_id": userID}, nil, nil)
}

// RemoveTaskVendorMember ends a user's vendor link. Admin only.
func (c *Client) RemoveTaskVendorMember(ctx context.Context, userID string) error {
	return c.call(ctx, http.MethodPost, taskPath("members", userID, "remove"), nil, nil, nil)
}

// MyTasks lists the work assigned to the caller, or to the caller's vendor.
func (c *Client) MyTasks(ctx context.Context) ([]TaskAssigned, error) {
	var out struct {
		Items []TaskAssigned `json:"items"`
	}
	return out.Items, c.call(ctx, http.MethodGet, taskPath("mine"), nil, nil, &out)
}

// MyTask reads one item assigned to the caller.
func (c *Client) MyTask(ctx context.Context, id string) (TaskAssigned, error) {
	var out TaskAssigned
	return out, c.call(ctx, http.MethodGet, taskPath("mine", id), nil, nil, &out)
}

// MoveMyTask starts ("in_progress") or finishes ("done") assigned work.
func (c *Client) MoveMyTask(ctx context.Context, id, to string) (TaskAssigned, error) {
	var out TaskAssigned
	return out, c.call(ctx, http.MethodPost, taskPath("mine", id, "move"), map[string]string{"to": to}, nil, &out)
}

// MyTaskComments lists the comments an assignee may read.
func (c *Client) MyTaskComments(ctx context.Context, id string) ([]TaskAssignedComment, error) {
	var out struct {
		Comments []TaskAssignedComment `json:"comments"`
	}
	return out.Comments, c.call(ctx, http.MethodGet, taskPath("mine", id, "comments"), nil, nil, &out)
}

// CommentMyTask adds an assignee's comment, which staff see.
func (c *Client) CommentMyTask(ctx context.Context, id, body string) error {
	return c.call(ctx, http.MethodPost, taskPath("mine", id, "comments"), map[string]string{"body": body}, nil, nil)
}
