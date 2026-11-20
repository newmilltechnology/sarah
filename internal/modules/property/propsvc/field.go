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

// Field workers are maintenance techs and vendor users. The core's decision
// denies their roles everything, so this module serves them itself, and
// only with the jobs assigned to them: never residents, leases, money or
// documents.

// Audit actions for field workers and vendor members.
const (
	ActionJobRead            = "property.job_read"
	ActionJobMove            = "property.job_move"
	ActionVendorMemberAdd    = "property.vendor_member_add"
	ActionVendorMemberRemove = "property.vendor_member_remove"
)

// ObjectVendorMember is a user's link to a vendor.
const ObjectVendorMember = "property_vendor_member"

// Job is what a field worker sees of a request: the repair and where it
// is. The resident's name and contact details are not in it.
type Job struct {
	ID           string
	Category     property.Category
	Priority     property.Priority
	Summary      string
	Details      string
	Status       property.RequestStatus
	Emergency    bool
	ScheduledFor *time.Time
	ClosedAt     *time.Time
	CreatedAt    time.Time

	UnitLabel      string
	PropertyName   string
	Street         string
	City           string
	Region         string
	PostalCode     string
	AssignedToUser bool // to this worker, not to their vendor
}

// fieldWorker reports whether a is a field worker the module may serve:
// an enabled, MFA-verified maintenance tech or vendor user of a tenant.
func fieldWorker(a authz.Actor) bool {
	return authz.PropertyRole(a.Role) && !a.Disabled && a.MFAVerified && ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID)
}

// worker is the field worker's identity for job lookups.
type worker struct {
	userID   string
	vendorID string // the vendor a vendor user works for; empty for a tech
}

func (w worker) assigned(r property.Request) bool {
	if w.vendorID != "" {
		return r.AssigneeVendorID == w.vendorID
	}
	return r.AssigneeUserID == w.userID
}

// fieldAllow checks a field worker for one step: the role rules, the
// module switch, and, for a vendor user, a current link to a vendor that is
// not archived. Every refusal is audited.
func (s *Service) fieldAllow(ctx context.Context, a authz.Actor, action, objID string) (worker, error) {
	tenant, actor := a.TenantID, a.UserID
	if !ids.IsUUID(tenant) {
		tenant = ""
	}
	if !ids.IsUUID(actor) {
		actor = ""
	}
	if !fieldWorker(a) {
		_ = s.record(ctx, tenant, actor, action, ObjectRequest, objID, OutcomeDenied)
		return worker{}, ErrForbidden
	}
	cfg, err := s.config.Config(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, objID, OutcomeError)
		return worker{}, ErrInternal
	}
	if !cfg.Enabled {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, objID, OutcomeDenied)
		return worker{}, ErrOff
	}
	w := worker{userID: a.UserID}
	if a.Role != authz.RoleVendor {
		return w, nil
	}
	vendorID, err := s.store.VendorOf(ctx, a.TenantID, a.UserID)
	if err == nil {
		var v property.Vendor
		v, err = s.store.GetVendor(ctx, a.TenantID, vendorID)
		if err == nil && v.Archived {
			err = ErrNotFound
		}
	}
	if errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, objID, OutcomeDenied)
		return worker{}, ErrForbidden
	}
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, objID, OutcomeError)
		return worker{}, ErrInternal
	}
	w.vendorID = vendorID
	return w, nil
}

// MyJobs returns the approved jobs assigned to the field worker, or to
// their vendor, that are not finished, oldest first. The read is audited.
func (s *Service) MyJobs(ctx context.Context, a authz.Actor) ([]Job, error) {
	w, err := s.fieldAllow(ctx, a, ActionJobRead, "")
	if err != nil {
		return nil, err
	}
	rs, err := s.store.ListAssigned(ctx, a.TenantID, Assignee{UserID: w.userID, VendorID: w.vendorID})
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionJobRead, ObjectRequest, "", OutcomeError)
		return nil, ErrInternal
	}
	out := make([]Job, 0, len(rs))
	for _, r := range rs {
		if !w.assigned(r) || r.Status == property.Pending || r.Status.Closed() {
			continue // the store's filter, checked again
		}
		j, err := s.job(ctx, r, w)
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, ActionJobRead, ObjectRequest, "", OutcomeError)
			return nil, ErrInternal
		}
		out = append(out, j)
	}
	return out, s.record(ctx, a.TenantID, a.UserID, ActionJobRead, ObjectRequest, "", OutcomeAllowed)
}

// MyJob returns one job assigned to the field worker. A request that is not
// theirs reads as not found. The read is audited.
func (s *Service) MyJob(ctx context.Context, a authz.Actor, id string) (Job, error) {
	r, w, err := s.fieldRequest(ctx, a, ActionJobRead, id)
	if err != nil {
		return Job{}, err
	}
	j, err := s.job(ctx, r, w)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionJobRead, ObjectRequest, id, OutcomeError)
		return Job{}, ErrInternal
	}
	return j, s.record(ctx, a.TenantID, a.UserID, ActionJobRead, ObjectRequest, id, OutcomeAllowed)
}

// MoveMyJob lets a field worker start a job or mark it done: open or
// scheduled to in_progress, and any of those to done. Scheduling, assigning
// and cancelling stay with the administrator.
func (s *Service) MoveMyJob(ctx context.Context, a authz.Actor, id string, to property.RequestStatus) (Job, error) {
	r, w, err := s.fieldRequest(ctx, a, ActionJobMove, id)
	if err != nil {
		return Job{}, err
	}
	from := r.Status
	if (to != property.InProgress && to != property.Done) || property.RequestTransition(from, to) != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionJobMove, ObjectRequest, id, OutcomeDenied)
		return Job{}, ErrInvalid
	}
	now := s.now()
	r.Status, r.UpdatedAt = to, now
	if to == property.Done {
		r.ClosedAt = &now
	}
	if r.Validate() != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionJobMove, ObjectRequest, id, OutcomeDenied)
		return Job{}, ErrInvalid
	}
	st := step{action: ActionJobMove, objType: ObjectRequest, objID: id}
	if err := s.commit(ctx, a, st, func() error { return s.store.UpdateRequest(ctx, r, from) }); err != nil {
		return Job{}, err
	}
	j, err := s.job(ctx, r, w)
	if err != nil {
		return Job{}, ErrInternal // the move is saved; the caller reloads
	}
	return j, nil
}

// fieldRequest loads a request for a field worker: it must be approved,
// not finished, and assigned to them or their vendor; anything else is not
// found, audited.
func (s *Service) fieldRequest(ctx context.Context, a authz.Actor, action, id string) (property.Request, worker, error) {
	if !ids.IsUUID(id) {
		return property.Request{}, worker{}, ErrNotFoundClient
	}
	w, err := s.fieldAllow(ctx, a, action, id)
	if err != nil {
		return property.Request{}, worker{}, err
	}
	r, err := s.store.GetRequest(ctx, a.TenantID, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, id, OutcomeError)
		return property.Request{}, worker{}, ErrInternal
	}
	if err != nil || !w.assigned(r) || r.Status == property.Pending || r.Status.Closed() {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectRequest, id, OutcomeDenied)
		return property.Request{}, worker{}, ErrNotFoundClient
	}
	return r, w, nil
}

func (s *Service) job(ctx context.Context, r property.Request, w worker) (Job, error) {
	u, err := s.store.GetUnit(ctx, r.TenantID, r.UnitID)
	if err != nil {
		return Job{}, err
	}
	p, err := s.store.GetProperty(ctx, r.TenantID, u.PropertyID)
	if err != nil {
		return Job{}, err
	}
	return Job{ID: r.ID, Category: r.Category, Priority: r.Priority, Summary: r.Summary, Details: r.Details,
		Status: r.Status, Emergency: r.Emergency, ScheduledFor: r.ScheduledFor, ClosedAt: r.ClosedAt, CreatedAt: r.CreatedAt,
		UnitLabel: u.Label, PropertyName: p.Name, Street: p.Street, City: p.City, Region: p.Region, PostalCode: p.PostalCode,
		AssignedToUser: r.AssigneeUserID == w.userID}, nil
}

// AddVendorMember links a vendor-role user to an approved vendor, so they
// see that vendor's jobs. Admin only.
func (s *Service) AddVendorMember(ctx context.Context, a authz.Actor, vendorID, userID string) error {
	st := step{action: ActionVendorMemberAdd, objType: ObjectVendorMember, objID: userID, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if !ids.IsUUID(vendorID) || !ids.IsUUID(userID) {
		return ErrInvalid
	}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	v, err := s.store.GetVendor(ctx, a.TenantID, vendorID)
	if errors.Is(err, ErrNotFound) || err == nil && v.Archived {
		return s.deny(ctx, a, st)
	}
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, userID, OutcomeError)
		return ErrInternal
	}
	err = s.commit(ctx, a, st, func() error { return s.store.AddVendorMember(ctx, a.TenantID, vendorID, userID, a.UserID) })
	if errors.Is(err, ErrNotFoundClient) {
		return ErrInvalid // not a vendor-role user of this business
	}
	return err
}

// RemoveVendorMember ends a user's link to their vendor. Admin only.
func (s *Service) RemoveVendorMember(ctx context.Context, a authz.Actor, userID string) error {
	st := step{action: ActionVendorMemberRemove, objType: ObjectVendorMember, objID: userID, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true}
	if !ids.IsUUID(userID) {
		return ErrNotFoundClient
	}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	return s.commit(ctx, a, st, func() error { return s.store.RemoveVendorMember(ctx, a.TenantID, userID) })
}

// VendorMembers lists the user ids working for a vendor. Admin only.
func (s *Service) VendorMembers(ctx context.Context, a authz.Actor, vendorID string) ([]string, error) {
	st := step{action: ActionVendorRead, objType: ObjectVendor, objID: vendorID, class: phiguard.P0, act: authz.ActionRead, adminOnly: true, hidden: true}
	if !ids.IsUUID(vendorID) {
		return nil, ErrNotFoundClient
	}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListVendorMembers(ctx, a.TenantID, vendorID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, vendorID, OutcomeError)
		return nil, ErrInternal
	}
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, vendorID, OutcomeAllowed)
}
