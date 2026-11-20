package propsvc

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// VendorInput is what the administrator enters for an approved vendor.
type VendorInput struct {
	Name, Phone, Email string
	Trade              property.Category
	Archived           bool // updates only; an archived vendor takes no new requests
}

// CreateVendor adds an approved vendor. Admin only.
func (s *Service) CreateVendor(ctx context.Context, a authz.Actor, in VendorInput) (property.Vendor, error) {
	id, err := newID()
	if err != nil {
		return property.Vendor{}, err
	}
	st := step{action: ActionVendorCreate, objType: ObjectVendor, objID: id, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Vendor{}, err
	}
	v := property.Vendor{ID: id, TenantID: a.TenantID, Name: in.Name, Trade: in.Trade, Phone: in.Phone, Email: in.Email,
		Synthetic: true, CreatedAt: s.now()}
	if v.Validate() != nil {
		return property.Vendor{}, s.deny(ctx, a, st)
	}
	return v, s.commit(ctx, a, st, func() error { return s.store.InsertVendor(ctx, v, a.UserID) })
}

// UpdateVendor changes a vendor's details, or archives it. Admin only.
func (s *Service) UpdateVendor(ctx context.Context, a authz.Actor, id string, in VendorInput) (property.Vendor, error) {
	v, err := load(ctx, s, a, ObjectVendor, id, func() (property.Vendor, error) { return s.store.GetVendor(ctx, a.TenantID, id) })
	if err != nil {
		return property.Vendor{}, err
	}
	st := step{action: ActionVendorUpdate, objType: ObjectVendor, objID: id, class: phiguard.P0, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Vendor{}, err
	}
	v.Name, v.Trade, v.Phone, v.Email, v.Archived = in.Name, in.Trade, in.Phone, in.Email, in.Archived
	if v.Validate() != nil {
		return property.Vendor{}, s.deny(ctx, a, st)
	}
	return v, s.commit(ctx, a, st, func() error { return s.store.UpdateVendor(ctx, v) })
}

// ListVendors returns the business's vendors by name, archived ones too.
func (s *Service) ListVendors(ctx context.Context, a authz.Actor) ([]property.Vendor, error) {
	st := step{action: ActionVendorRead, objType: ObjectVendor, class: phiguard.P0, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListVendors(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeError)
		return nil, ErrInternal
	}
	return out, nil
}
