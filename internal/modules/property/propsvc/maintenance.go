package propsvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// RequestInput is what the office enters to open a maintenance request.
type RequestInput struct {
	UnitID     string
	ResidentID string // may be empty
	Category   property.Category
	Priority   property.Priority
	Summary    string
	Details    string
	// Emergency skips approval: the request starts open.
	Emergency bool
}

// OpenRequest opens a maintenance request on a unit. It waits for the
// administrator's approval, unless it is an emergency.
func (s *Service) OpenRequest(ctx context.Context, a authz.Actor, in RequestInput) (property.Request, error) {
	id, err := newID()
	if err != nil {
		return property.Request{}, err
	}
	st := step{action: ActionRequestOpen, objType: ObjectRequest, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Request{}, err
	}
	now := s.now()
	r := property.Request{ID: id, TenantID: a.TenantID, UnitID: in.UnitID, ResidentID: in.ResidentID, Category: in.Category,
		Priority: in.Priority, Summary: in.Summary, Details: in.Details, Status: property.Pending, Emergency: in.Emergency,
		Synthetic: true, CreatedAt: now, UpdatedAt: now}
	if in.Emergency {
		r.Status = property.Open
	}
	if r.Validate() != nil {
		return property.Request{}, s.deny(ctx, a, st)
	}
	return r, s.commit(ctx, a, st, func() error { return s.store.InsertRequest(ctx, r, a.UserID) })
}

// RequestMove is a change to a request: a new status (with the time for
// scheduled), and optionally a new priority or details.
type RequestMove struct {
	To           property.RequestStatus
	ScheduledFor time.Time // scheduled only
	Priority     property.Priority
	Details      *string
}

// MoveRequest moves a request along its allowed statuses. Approving and
// declining have their own calls, ApproveRequest and DeclineRequest.
func (s *Service) MoveRequest(ctx context.Context, a authz.Actor, id string, mv RequestMove) (property.Request, error) {
	r, err := load(ctx, s, a, ObjectRequest, id, func() (property.Request, error) { return s.store.GetRequest(ctx, a.TenantID, id) })
	if err != nil {
		return property.Request{}, err
	}
	st := step{action: ActionRequestMove, objType: ObjectRequest, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Request{}, err
	}
	from := r.Status
	if from == property.Pending && mv.To != property.Cancelled || mv.To == property.Declined {
		return property.Request{}, s.deny(ctx, a, st)
	}
	if mv.To != from && property.RequestTransition(from, mv.To) != nil {
		return property.Request{}, s.deny(ctx, a, st)
	}
	if mv.To == from && from.Closed() {
		return property.Request{}, s.deny(ctx, a, st)
	}
	now := s.now()
	r.Status, r.UpdatedAt, r.ScheduledFor, r.ClosedAt = mv.To, now, nil, nil
	if mv.To == property.Scheduled {
		at := mv.ScheduledFor.UTC()
		if mv.ScheduledFor.IsZero() {
			return property.Request{}, s.deny(ctx, a, st)
		}
		r.ScheduledFor = &at
	}
	if mv.To.Closed() {
		r.ClosedAt = &now
	}
	if mv.Priority != "" {
		r.Priority = mv.Priority
	}
	if mv.Details != nil {
		r.Details = *mv.Details
	}
	if r.Validate() != nil {
		return property.Request{}, s.deny(ctx, a, st)
	}
	return r, s.commit(ctx, a, st, func() error { return s.store.UpdateRequest(ctx, r, from) })
}

// GetRequest returns one request. The read is audited.
func (s *Service) GetRequest(ctx context.Context, a authz.Actor, id string) (property.Request, error) {
	r, err := load(ctx, s, a, ObjectRequest, id, func() (property.Request, error) { return s.store.GetRequest(ctx, a.TenantID, id) })
	if err != nil {
		return property.Request{}, err
	}
	st := step{action: ActionRequestRead, objType: ObjectRequest, objID: id, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Request{}, err
	}
	return r, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeAllowed)
}

// ListRequests returns requests newest first; open ones only when openOnly.
// The read is audited.
func (s *Service) ListRequests(ctx context.Context, a authz.Actor, openOnly bool) ([]property.Request, error) {
	st := step{action: ActionRequestRead, objType: ObjectRequest, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListRequests(ctx, a.TenantID, openOnly)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeError)
		return nil, ErrInternal
	}
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeAllowed)
}

// Assignee is who does the work: a staff user (a maintenance tech or an
// admin) or an approved vendor. Exactly one is set.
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

// ApproveRequest approves a pending request and assigns it. Admin only.
func (s *Service) ApproveRequest(ctx context.Context, a authz.Actor, id string, who Assignee) (property.Request, error) {
	return s.decide(ctx, a, id, ActionRequestApprove, func(r *property.Request) bool {
		if r.Status != property.Pending {
			return false
		}
		r.Status, r.AssigneeUserID, r.AssigneeVendorID = property.Open, who.UserID, who.VendorID
		return true
	}, &who)
}

// DeclineRequest refuses a pending request, with a reason the resident
// sees. Admin only.
func (s *Service) DeclineRequest(ctx context.Context, a authz.Actor, id, reason string) (property.Request, error) {
	return s.decide(ctx, a, id, ActionRequestDecline, func(r *property.Request) bool {
		if r.Status != property.Pending {
			return false
		}
		at := s.now()
		r.Status, r.DeclineReason, r.ClosedAt = property.Declined, reason, &at
		return true
	}, nil)
}

// AssignRequest gives an approved request that is not finished to someone
// else. Admin only.
func (s *Service) AssignRequest(ctx context.Context, a authz.Actor, id string, who Assignee) (property.Request, error) {
	return s.decide(ctx, a, id, ActionRequestAssign, func(r *property.Request) bool {
		if r.Status == property.Pending || r.Status.Closed() {
			return false
		}
		r.AssigneeUserID, r.AssigneeVendorID = who.UserID, who.VendorID
		return true
	}, &who)
}

// decide runs one of the administrator's decisions on a request: change
// edits the request and reports whether its state allows the decision; who,
// when set, must be assignable.
func (s *Service) decide(ctx context.Context, a authz.Actor, id, action string, change func(*property.Request) bool, who *Assignee) (property.Request, error) {
	r, err := load(ctx, s, a, ObjectRequest, id, func() (property.Request, error) { return s.store.GetRequest(ctx, a.TenantID, id) })
	if err != nil {
		return property.Request{}, err
	}
	st := step{action: action, objType: ObjectRequest, objID: id, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Request{}, err
	}
	if who != nil {
		ok, err := s.assignable(ctx, a.TenantID, *who)
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeError)
			return property.Request{}, ErrInternal
		}
		if !ok {
			return property.Request{}, s.deny(ctx, a, st)
		}
	}
	from := r.Status
	if !change(&r) {
		return property.Request{}, s.deny(ctx, a, st)
	}
	r.UpdatedAt = s.now()
	if r.Validate() != nil {
		return property.Request{}, s.deny(ctx, a, st)
	}
	return r, s.commit(ctx, a, st, func() error { return s.store.UpdateRequest(ctx, r, from) })
}
