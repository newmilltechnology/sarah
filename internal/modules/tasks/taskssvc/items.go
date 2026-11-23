package taskssvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
)

// OpenInput is what staff enter to open a work item.
type OpenInput struct {
	OwnerType string
	OwnerID   string
	Category  string
	Title     string
	Details   string
	Priority  tasks.Priority
	// Emergency skips approval: the item starts open.
	Emergency bool
	DueAt     *time.Time
	// Requester is optional: who asked.
	Requester tasks.Requester
}

// itemStep is the guarded step for one item on owner o.
func (s *Service) itemStep(ctx context.Context, a authz.Actor, action, id string, o tasks.Owner, ownerID string, act authz.Action) step {
	st := step{action: action, objType: ObjectItem, objID: id, class: o.Class, act: act, hidden: act == authz.ActionRead}
	if o.ClientRef != nil {
		st.clientRef = o.ClientRef(ctx, a.TenantID, ownerID)
	}
	return st
}

// ownerAllows runs the owning module's own rule on the item's record.
func (s *Service) ownerAllows(ctx context.Context, a authz.Actor, st step, o tasks.Owner, ownerID string) error {
	check := o.MayRead
	refused := error(ErrNotFoundClient)
	if st.act == authz.ActionWrite {
		check, refused = o.MayWrite, ErrForbidden
	}
	if err := check(ctx, a, ownerID); err != nil {
		return s.deny(ctx, a, st, refused)
	}
	return nil
}

// unknownOwner audits a request for an owner type no module registered.
func (s *Service) unknownOwner(ctx context.Context, a authz.Actor, action, id string) error {
	_ = s.record(ctx, a, action, ObjectItem, id, OutcomeDenied)
	return ErrNotFoundClient
}

// Open opens a work item on a record. It waits for approval when the owner
// type asks for it, unless it is an emergency.
func (s *Service) Open(ctx context.Context, a authz.Actor, in OpenInput) (tasks.Item, error) {
	id, err := newID()
	if err != nil {
		return tasks.Item{}, err
	}
	o, ok := s.owners.Owner(in.OwnerType)
	if !ok || !tasks.ValidOwnerID(in.OwnerID) {
		return tasks.Item{}, s.unknownOwner(ctx, a, ActionItemOpen, id)
	}
	st := s.itemStep(ctx, a, ActionItemOpen, id, o, in.OwnerID, authz.ActionWrite)
	if err := s.allow(ctx, a, st); err != nil {
		return tasks.Item{}, err
	}
	if o.Exists(ctx, a.TenantID, in.OwnerID) != nil {
		return tasks.Item{}, s.deny(ctx, a, st, ErrNotFoundClient)
	}
	if err := s.ownerAllows(ctx, a, st, o, in.OwnerID); err != nil {
		return tasks.Item{}, err
	}
	now := s.now()
	it := tasks.Item{ID: id, TenantID: a.TenantID, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Category: in.Category,
		Title: in.Title, Details: in.Details, Priority: in.Priority, Emergency: in.Emergency, Status: tasks.Open,
		DueAt: utcPtr(in.DueAt), Requester: in.Requester, CreatedBy: a.UserID, Synthetic: true, CreatedAt: now, UpdatedAt: now}
	if o.Approval && !in.Emergency {
		it.Status = tasks.Pending
	}
	if !o.HasCategory(it.Category) || it.Validate() != nil {
		return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
	}
	return it, s.commit(ctx, a, st, func() error { return s.store.InsertItem(ctx, it) })
}

// loadItem fetches an item and its owner for a staff step. A malformed id,
// a missing item or an unregistered owner type is not found, audited.
func (s *Service) loadItem(ctx context.Context, a authz.Actor, action, id string, act authz.Action) (tasks.Item, tasks.Owner, step, error) {
	if !ids.IsUUID(id) || !ids.IsUUID(a.TenantID) {
		return tasks.Item{}, tasks.Owner{}, step{}, ErrNotFoundClient
	}
	it, err := s.store.GetItem(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) {
		return tasks.Item{}, tasks.Owner{}, step{}, s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: ObjectItem, ID: id})
	}
	if err != nil {
		_ = s.record(ctx, a, action, ObjectItem, id, OutcomeError)
		return tasks.Item{}, tasks.Owner{}, step{}, ErrInternal
	}
	o, ok := s.owners.Owner(it.OwnerType)
	if !ok {
		return tasks.Item{}, tasks.Owner{}, step{}, s.unknownOwner(ctx, a, action, id)
	}
	st := s.itemStep(ctx, a, action, id, o, it.OwnerID, act)
	if err := s.allow(ctx, a, st); err != nil {
		return tasks.Item{}, tasks.Owner{}, step{}, err
	}
	if err := s.ownerAllows(ctx, a, st, o, it.OwnerID); err != nil {
		return tasks.Item{}, tasks.Owner{}, step{}, err
	}
	return it, o, st, nil
}

// Get returns one work item. The read is audited.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (tasks.Item, error) {
	it, _, st, err := s.loadItem(ctx, a, ActionItemRead, id, authz.ActionRead)
	if err != nil {
		return tasks.Item{}, err
	}
	return it, s.record(ctx, a, st.action, st.objType, id, OutcomeAllowed)
}

// List returns the work items of one owner type that match f, newest first
// unless f says otherwise. With an owner id, the owner's rule runs once;
// without one, items whose record the actor may not read are left out.
// The read is audited.
func (s *Service) List(ctx context.Context, a authz.Actor, f Filter) ([]tasks.Item, error) {
	o, ok := s.owners.Owner(f.OwnerType)
	if !ok || f.OwnerID != "" && !tasks.ValidOwnerID(f.OwnerID) || f.Limit < 0 || f.Limit > MaxList ||
		f.Requester != (tasks.Requester{}) && !f.Requester.Valid() ||
		f.AssigneeUserID != "" && !ids.IsUUID(f.AssigneeUserID) || f.AssigneeVendorID != "" && !ids.IsUUID(f.AssigneeVendorID) {
		_ = s.record(ctx, a, ActionItemRead, ObjectItem, "", OutcomeDenied)
		return nil, ErrInvalid
	}
	for _, st := range f.Statuses {
		if !st.Valid() {
			_ = s.record(ctx, a, ActionItemRead, ObjectItem, "", OutcomeDenied)
			return nil, ErrInvalid
		}
	}
	st := s.itemStep(ctx, a, ActionItemRead, "", o, f.OwnerID, authz.ActionRead)
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	if f.OwnerID != "" {
		if err := s.ownerAllows(ctx, a, st, o, f.OwnerID); err != nil {
			return nil, err
		}
	}
	all, err := s.store.ListItems(ctx, a.TenantID, f)
	if err != nil {
		return nil, s.fail(ctx, a, st)
	}
	out := make([]tasks.Item, 0, len(all))
	for _, it := range all {
		if it.OwnerType != f.OwnerType {
			continue // the store's filter, checked again
		}
		if f.OwnerID == "" && o.MayRead(ctx, a, it.OwnerID) != nil {
			continue
		}
		out = append(out, it)
	}
	return out, s.record(ctx, a, st.action, st.objType, "", OutcomeAllowed)
}

// Move is a change to an item: a new status (with the time for scheduled),
// and optionally a new priority, details or due date. To equal to the
// current status changes the other fields only.
type Move struct {
	To           tasks.Status
	ScheduledFor time.Time // scheduled only
	Priority     tasks.Priority
	Details      *string
	DueAt        *time.Time
	ClearDue     bool
}

// MoveItem moves an item along its allowed statuses. Approving and
// declining have their own calls, Approve and Decline.
func (s *Service) MoveItem(ctx context.Context, a authz.Actor, id string, mv Move) (tasks.Item, error) {
	it, o, st, err := s.loadItem(ctx, a, ActionItemMove, id, authz.ActionWrite)
	if err != nil {
		return tasks.Item{}, err
	}
	from := it.Status
	switch {
	case !mv.To.Valid(), mv.To == tasks.Declined,
		from == tasks.Pending && mv.To != tasks.Cancelled && mv.To != tasks.Pending,
		mv.To != from && tasks.Transition(from, mv.To) != nil,
		mv.To == from && from.Final(),
		mv.To == tasks.Scheduled && from != tasks.Scheduled && mv.ScheduledFor.IsZero():
		return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
	}
	now := s.now()
	if mv.To != from {
		it.Status, it.ScheduledFor, it.ClosedAt = mv.To, nil, nil
		if mv.To.Final() {
			it.ClosedAt = &now
		}
	}
	if mv.To == tasks.Scheduled && !mv.ScheduledFor.IsZero() {
		at := mv.ScheduledFor.UTC().Truncate(time.Microsecond)
		it.ScheduledFor = &at
	}
	if mv.Priority != "" {
		it.Priority = mv.Priority
	}
	if mv.Details != nil {
		it.Details = *mv.Details
	}
	if mv.ClearDue {
		it.DueAt = nil
	} else if mv.DueAt != nil {
		it.DueAt = utcPtr(mv.DueAt)
	}
	it.UpdatedAt = now
	if it.Validate() != nil {
		return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.UpdateItem(ctx, it, from) }); err != nil {
		return tasks.Item{}, err
	}
	s.changed(ctx, o, it, from)
	return it, nil
}

// Assignee is who does the work: a staff user or an approved vendor.
// Exactly one is set.
type Assignee struct {
	UserID   string
	VendorID string
}

func (s *Service) assignable(ctx context.Context, tenantID string, who Assignee) (bool, error) {
	switch {
	case (who.UserID == "") == (who.VendorID == ""):
		return false, nil
	case who.UserID != "":
		if !ids.IsUUID(who.UserID) {
			return false, nil
		}
		return s.store.StaffAssignable(ctx, tenantID, who.UserID)
	}
	if !ids.IsUUID(who.VendorID) {
		return false, nil
	}
	v, err := s.store.GetVendor(ctx, tenantID, who.VendorID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !v.Archived, nil
}

// Approve approves a pending item and assigns it. Admin only.
func (s *Service) Approve(ctx context.Context, a authz.Actor, id string, who Assignee) (tasks.Item, error) {
	return s.decide(ctx, a, id, ActionItemApprove, func(it *tasks.Item) bool {
		if it.Status != tasks.Pending {
			return false
		}
		it.Status, it.AssigneeUserID, it.AssigneeVendorID = tasks.Open, who.UserID, who.VendorID
		return true
	}, &who)
}

// Decline refuses a pending item, with a reason the requester sees. Admin
// only.
func (s *Service) Decline(ctx context.Context, a authz.Actor, id, reason string) (tasks.Item, error) {
	return s.decide(ctx, a, id, ActionItemDecline, func(it *tasks.Item) bool {
		if it.Status != tasks.Pending {
			return false
		}
		at := s.now()
		it.Status, it.DeclineReason, it.ClosedAt = tasks.Declined, reason, &at
		return true
	}, nil)
}

// Assign gives an approved item that is not final to someone else. Admin
// only.
func (s *Service) Assign(ctx context.Context, a authz.Actor, id string, who Assignee) (tasks.Item, error) {
	return s.decide(ctx, a, id, ActionItemAssign, func(it *tasks.Item) bool {
		if it.Status == tasks.Pending || it.Status.Final() {
			return false
		}
		it.AssigneeUserID, it.AssigneeVendorID = who.UserID, who.VendorID
		return true
	}, &who)
}

// decide runs one of the administrator's decisions: change edits the item
// and reports whether its state allows the decision; who, when set, must be
// assignable.
func (s *Service) decide(ctx context.Context, a authz.Actor, id, action string, change func(*tasks.Item) bool, who *Assignee) (tasks.Item, error) {
	it, o, st, err := s.loadItem(ctx, a, action, id, authz.ActionWrite)
	if err != nil {
		return tasks.Item{}, err
	}
	if a.Role != authz.RoleAdmin {
		return tasks.Item{}, s.deny(ctx, a, st, ErrForbidden)
	}
	if who != nil {
		ok, err := s.assignable(ctx, a.TenantID, *who)
		if err != nil {
			return tasks.Item{}, s.fail(ctx, a, st)
		}
		if !ok {
			return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
		}
	}
	from := it.Status
	if !change(&it) {
		return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
	}
	it.UpdatedAt = s.now()
	if it.Validate() != nil {
		return tasks.Item{}, s.deny(ctx, a, st, ErrInvalid)
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.UpdateItem(ctx, it, from) }); err != nil {
		return tasks.Item{}, err
	}
	s.changed(ctx, o, it, from)
	return it, nil
}

// changed tells the owning module about a committed status change.
func (s *Service) changed(ctx context.Context, o tasks.Owner, it tasks.Item, from tasks.Status) {
	if o.Changed != nil && it.Status != from {
		o.Changed(ctx, it, from)
	}
}

// AddComment adds a staff comment to an item; shared ones are shown to the
// requester.
func (s *Service) AddComment(ctx context.Context, a authz.Actor, id, body string, shared bool) (tasks.Comment, error) {
	_, _, st, err := s.loadItem(ctx, a, ActionCommentAdd, id, authz.ActionWrite)
	if err != nil {
		return tasks.Comment{}, err
	}
	return s.addComment(ctx, a, st, tasks.Comment{ItemID: id, AuthorUserID: a.UserID, Body: body, Shared: shared})
}

func (s *Service) addComment(ctx context.Context, a authz.Actor, st step, c tasks.Comment) (tasks.Comment, error) {
	cid, err := newID()
	if err != nil {
		return tasks.Comment{}, err
	}
	c.ID, c.TenantID, c.Synthetic, c.CreatedAt = cid, a.TenantID, true, s.now()
	if c.Validate() != nil {
		return tasks.Comment{}, s.deny(ctx, a, st, ErrInvalid)
	}
	return c, s.commit(ctx, a, st, func() error { return s.store.InsertComment(ctx, c) })
}

// Comments returns an item's comments, oldest first. The read is audited.
func (s *Service) Comments(ctx context.Context, a authz.Actor, id string) ([]tasks.Comment, error) {
	_, _, st, err := s.loadItem(ctx, a, ActionCommentRead, id, authz.ActionRead)
	if err != nil {
		return nil, err
	}
	out, err := s.store.ListComments(ctx, a.TenantID, id, false)
	if err != nil {
		return nil, s.fail(ctx, a, st)
	}
	return out, s.record(ctx, a, st.action, st.objType, id, OutcomeAllowed)
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}
