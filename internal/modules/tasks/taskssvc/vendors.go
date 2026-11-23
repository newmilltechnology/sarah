package taskssvc

import (
	"context"
	"errors"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/phiguard"
)

// VendorInput is a vendor's details as staff enter them.
type VendorInput struct {
	Name  string
	Trade string // one of the registered categories, or ""
	Phone string
	Email string
}

func (s *Service) tradeOK(trade string) bool {
	if trade == "" {
		return true
	}
	for _, c := range s.owners.Categories() {
		if c == trade {
			return true
		}
	}
	return false
}

// CreateVendor adds an approved vendor. Admin only.
func (s *Service) CreateVendor(ctx context.Context, a authz.Actor, in VendorInput) (tasks.Vendor, error) {
	id, err := newID()
	if err != nil {
		return tasks.Vendor{}, err
	}
	st := step{action: ActionVendorCreate, objType: ObjectVendor, objID: id, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true}
	if err := s.allow(ctx, a, st); err != nil {
		return tasks.Vendor{}, err
	}
	v := tasks.Vendor{ID: id, TenantID: a.TenantID, Name: in.Name, Trade: in.Trade, Phone: in.Phone, Email: in.Email,
		Synthetic: true, CreatedAt: s.now()}
	if !s.tradeOK(v.Trade) || v.Validate() != nil {
		return tasks.Vendor{}, s.deny(ctx, a, st, ErrInvalid)
	}
	return v, s.commit(ctx, a, st, func() error { return s.store.InsertVendor(ctx, v, a.UserID) })
}

// UpdateVendor changes a vendor's details and archived flag. Admin only.
func (s *Service) UpdateVendor(ctx context.Context, a authz.Actor, id string, in VendorInput, archived bool) (tasks.Vendor, error) {
	st := step{action: ActionVendorUpdate, objType: ObjectVendor, objID: id, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true}
	if !ids.IsUUID(id) {
		return tasks.Vendor{}, ErrNotFoundClient
	}
	if err := s.allow(ctx, a, st); err != nil {
		return tasks.Vendor{}, err
	}
	v, err := s.store.GetVendor(ctx, a.TenantID, id)
	if err != nil {
		return tasks.Vendor{}, s.mapped(ctx, a, st, err)
	}
	v.Name, v.Trade, v.Phone, v.Email, v.Archived = in.Name, in.Trade, in.Phone, in.Email, archived
	if !s.tradeOK(v.Trade) || v.Validate() != nil {
		return tasks.Vendor{}, s.deny(ctx, a, st, ErrInvalid)
	}
	return v, s.commit(ctx, a, st, func() error { return s.store.UpdateVendor(ctx, v) })
}

// Vendors lists the business's vendors, archived ones included. P0: any
// staff role. The read is audited.
func (s *Service) Vendors(ctx context.Context, a authz.Actor) ([]tasks.Vendor, error) {
	st := step{action: ActionVendorRead, objType: ObjectVendor, class: phiguard.P0, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListVendors(ctx, a.TenantID)
	if err != nil {
		return nil, s.fail(ctx, a, st)
	}
	return out, s.record(ctx, a, st.action, st.objType, "", OutcomeAllowed)
}

// AddVendorMember links a vendor-role user to an approved vendor, so they
// see that vendor's work. Admin only.
func (s *Service) AddVendorMember(ctx context.Context, a authz.Actor, vendorID, userID string) error {
	st := step{action: ActionMemberAdd, objType: ObjectVendorMember, objID: userID, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true}
	if !ids.IsUUID(vendorID) || !ids.IsUUID(userID) {
		return ErrInvalid
	}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	v, err := s.store.GetVendor(ctx, a.TenantID, vendorID)
	if errors.Is(err, ErrNotFound) || err == nil && v.Archived {
		return s.deny(ctx, a, st, ErrInvalid)
	}
	if err != nil {
		return s.fail(ctx, a, st)
	}
	err = s.commit(ctx, a, st, func() error { return s.store.AddVendorMember(ctx, a.TenantID, vendorID, userID, a.UserID) })
	if errors.Is(err, ErrNotFoundClient) {
		return ErrInvalid // not a vendor-role user of this business
	}
	return err
}

// RemoveVendorMember ends a user's link to their vendor. Admin only.
func (s *Service) RemoveVendorMember(ctx context.Context, a authz.Actor, userID string) error {
	st := step{action: ActionMemberRemove, objType: ObjectVendorMember, objID: userID, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true}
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
		return nil, s.fail(ctx, a, st)
	}
	return out, s.record(ctx, a, st.action, st.objType, vendorID, OutcomeAllowed)
}

// OwnerTypes is the owner types this build registers, for staff pages to
// offer. It is the build's configuration, not records, so an allowed call
// is not audited; a refused one is, by the guard.
func (s *Service) OwnerTypes(ctx context.Context, a authz.Actor) ([]tasks.OwnerInfo, error) {
	st := step{action: ActionItemRead, objType: ObjectItem, class: phiguard.P0, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	return s.owners.Infos(), nil
}
