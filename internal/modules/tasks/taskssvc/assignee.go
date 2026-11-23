package taskssvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
)

// The assignee's own view. The core's decision denies the field roles
// (maintenance_tech and vendor) every core object, so this module serves
// any signed-in worker itself, and only with the approved, unfinished items
// assigned to them or to their vendor: never the requester, and of the
// owner only its Place.

// Assigned is what an assignee sees of an item.
type Assigned struct {
	ID           string
	OwnerType    string
	Category     string
	Title        string
	Details      string
	Priority     tasks.Priority
	Emergency    bool
	Status       tasks.Status
	DueAt        *time.Time
	ScheduledFor *time.Time
	CreatedAt    time.Time
	Place        tasks.Place
	// AssignedToMe is true when the item is the worker's own, not their
	// vendor's.
	AssignedToMe bool
}

// AssignedComment is a comment as an assignee sees it: by staff, or by "the
// requester", never naming them.
type AssignedComment struct {
	ID          string
	ByRequester bool
	ByMe        bool
	Body        string
	Shared      bool
	CreatedAt   time.Time
}

// worker is the assignee's identity for lookups.
type worker struct {
	userID   string
	vendorID string // the vendor a vendor user works for; empty otherwise
}

func (w worker) assigned(it tasks.Item) bool {
	if w.vendorID != "" {
		return it.AssigneeVendorID == w.vendorID
	}
	return it.AssigneeUserID == w.userID
}

func live(it tasks.Item) bool { return it.Status != tasks.Pending && !it.Status.Final() }

// workerAllow checks an assignee for one step: an enabled, MFA-verified
// user of a known role and, for a vendor user, a current link to a vendor
// that is not archived. Every refusal is audited.
func (s *Service) workerAllow(ctx context.Context, a authz.Actor, action, objID string) (worker, error) {
	if a.Disabled || !a.MFAVerified || !ids.IsUUID(a.TenantID) || !ids.IsUUID(a.UserID) || !authz.KnownRole(a.Role) {
		_ = s.record(ctx, a, action, ObjectItem, objID, OutcomeDenied)
		return worker{}, ErrForbidden
	}
	w := worker{userID: a.UserID}
	if a.Role != authz.RoleVendor {
		return w, nil
	}
	vendorID, err := s.store.VendorOf(ctx, a.TenantID, a.UserID)
	if err == nil {
		var v tasks.Vendor
		v, err = s.store.GetVendor(ctx, a.TenantID, vendorID)
		if err == nil && v.Archived {
			err = ErrNotFound
		}
	}
	if errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, a, action, ObjectItem, objID, OutcomeDenied)
		return worker{}, ErrForbidden
	}
	if err != nil {
		_ = s.record(ctx, a, action, ObjectItem, objID, OutcomeError)
		return worker{}, ErrInternal
	}
	w.vendorID = vendorID
	return w, nil
}

// MyWork returns the approved, unfinished items assigned to the worker or
// their vendor, oldest first. The read is audited.
func (s *Service) MyWork(ctx context.Context, a authz.Actor) ([]Assigned, error) {
	w, err := s.workerAllow(ctx, a, ActionMineRead, "")
	if err != nil {
		return nil, err
	}
	f := Filter{OpenOnly: true, OldestFirst: true}
	if w.vendorID != "" {
		f.AssigneeVendorID = w.vendorID
	} else {
		f.AssigneeUserID = w.userID
	}
	items, err := s.store.ListItems(ctx, a.TenantID, f)
	if err != nil {
		_ = s.record(ctx, a, ActionMineRead, ObjectItem, "", OutcomeError)
		return nil, ErrInternal
	}
	out := make([]Assigned, 0, len(items))
	for _, it := range items {
		if !w.assigned(it) || !live(it) {
			continue // the store's filter, checked again
		}
		out = append(out, s.assignedView(ctx, it, w))
	}
	return out, s.record(ctx, a, ActionMineRead, ObjectItem, "", OutcomeAllowed)
}

// MyItem returns one item assigned to the worker. Anything else is not
// found. The read is audited.
func (s *Service) MyItem(ctx context.Context, a authz.Actor, id string) (Assigned, error) {
	it, w, err := s.workerItem(ctx, a, ActionMineRead, id)
	if err != nil {
		return Assigned{}, err
	}
	return s.assignedView(ctx, it, w), s.record(ctx, a, ActionMineRead, ObjectItem, id, OutcomeAllowed)
}

// MoveMine lets an assignee start an item or mark it done: open or
// scheduled to in_progress, and any of those to done. Scheduling, assigning
// and cancelling stay with staff.
func (s *Service) MoveMine(ctx context.Context, a authz.Actor, id string, to tasks.Status) (Assigned, error) {
	it, w, err := s.workerItem(ctx, a, ActionMineMove, id)
	if err != nil {
		return Assigned{}, err
	}
	from := it.Status
	if to != tasks.InProgress && to != tasks.Done || tasks.Transition(from, to) != nil {
		_ = s.record(ctx, a, ActionMineMove, ObjectItem, id, OutcomeDenied)
		return Assigned{}, ErrInvalid
	}
	now := s.now()
	it.Status, it.ScheduledFor, it.UpdatedAt = to, nil, now
	if to == tasks.Done {
		it.ClosedAt = &now
	}
	if it.Validate() != nil {
		_ = s.record(ctx, a, ActionMineMove, ObjectItem, id, OutcomeDenied)
		return Assigned{}, ErrInvalid
	}
	st := step{action: ActionMineMove, objType: ObjectItem, objID: id}
	if err := s.commit(ctx, a, st, func() error { return s.store.UpdateItem(ctx, it, from) }); err != nil {
		return Assigned{}, err
	}
	if o, ok := s.owners.Owner(it.OwnerType); ok {
		s.changed(ctx, o, it, from)
	}
	return s.assignedView(ctx, it, w), nil
}

// CommentMine adds an assignee's comment to their item. It is not shared
// with the requester.
func (s *Service) CommentMine(ctx context.Context, a authz.Actor, id, body string) (AssignedComment, error) {
	if _, _, err := s.workerItem(ctx, a, ActionMineComment, id); err != nil {
		return AssignedComment{}, err
	}
	st := step{action: ActionMineComment, objType: ObjectComment, objID: id}
	c, err := s.addComment(ctx, a, st, tasks.Comment{ItemID: id, AuthorUserID: a.UserID, Body: body})
	if err != nil {
		return AssignedComment{}, err
	}
	return assignedComment(c, a.UserID), nil
}

// MyComments returns the comments on an item assigned to the worker,
// oldest first. The read is audited.
func (s *Service) MyComments(ctx context.Context, a authz.Actor, id string) ([]AssignedComment, error) {
	if _, _, err := s.workerItem(ctx, a, ActionMineRead, id); err != nil {
		return nil, err
	}
	cs, err := s.store.ListComments(ctx, a.TenantID, id, false)
	if err != nil {
		_ = s.record(ctx, a, ActionMineRead, ObjectComment, id, OutcomeError)
		return nil, ErrInternal
	}
	out := make([]AssignedComment, 0, len(cs))
	for _, c := range cs {
		out = append(out, assignedComment(c, a.UserID))
	}
	return out, s.record(ctx, a, ActionMineRead, ObjectComment, id, OutcomeAllowed)
}

func assignedComment(c tasks.Comment, me string) AssignedComment {
	return AssignedComment{ID: c.ID, ByRequester: c.AuthorUserID == "", ByMe: c.AuthorUserID == me, Body: c.Body,
		Shared: c.Shared, CreatedAt: c.CreatedAt}
}

// workerItem loads an item for an assignee: it must be approved, not final,
// and assigned to them or their vendor; anything else is not found,
// audited.
func (s *Service) workerItem(ctx context.Context, a authz.Actor, action, id string) (tasks.Item, worker, error) {
	if !ids.IsUUID(id) {
		return tasks.Item{}, worker{}, ErrNotFoundClient
	}
	w, err := s.workerAllow(ctx, a, action, id)
	if err != nil {
		return tasks.Item{}, worker{}, err
	}
	it, err := s.store.GetItem(ctx, a.TenantID, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, a, action, ObjectItem, id, OutcomeError)
		return tasks.Item{}, worker{}, ErrInternal
	}
	if err != nil || !w.assigned(it) || !live(it) {
		_ = s.record(ctx, a, action, ObjectItem, id, OutcomeDenied)
		return tasks.Item{}, worker{}, ErrNotFoundClient
	}
	return it, w, nil
}

// assignedView is the assignee's view of it. A Place the owner cannot give
// is left empty rather than failing the read.
func (s *Service) assignedView(ctx context.Context, it tasks.Item, w worker) Assigned {
	v := Assigned{ID: it.ID, OwnerType: it.OwnerType, Category: it.Category, Title: it.Title, Details: it.Details,
		Priority: it.Priority, Emergency: it.Emergency, Status: it.Status, DueAt: it.DueAt, ScheduledFor: it.ScheduledFor,
		CreatedAt: it.CreatedAt, AssignedToMe: it.AssigneeUserID == w.userID}
	if o, ok := s.owners.Owner(it.OwnerType); ok && o.Place != nil {
		if p, err := o.Place(ctx, it.TenantID, it.OwnerID); err == nil {
			v.Place = p
		}
	}
	return v
}
