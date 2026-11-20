package propsvc

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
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
}

// OpenRequest opens a maintenance request on a unit.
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
		Priority: in.Priority, Summary: in.Summary, Details: in.Details, Status: property.Open,
		Synthetic: true, CreatedAt: now, UpdatedAt: now}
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

// MoveRequest moves a request along its allowed statuses.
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
