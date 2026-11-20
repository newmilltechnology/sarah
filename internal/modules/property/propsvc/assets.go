package propsvc

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// PropertyInput is what the office enters for a property.
type PropertyInput struct {
	Name, Street, City, Region, PostalCode string
	Kind                                   property.Kind
	Archived                               bool // updates only
}

// CreateProperty adds a property. P0: admin only, by the core's rule.
func (s *Service) CreateProperty(ctx context.Context, a authz.Actor, in PropertyInput) (property.Property, error) {
	id, err := newID()
	if err != nil {
		return property.Property{}, err
	}
	st := step{action: ActionPropertyCreate, objType: ObjectProperty, objID: id, class: phiguard.P0, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Property{}, err
	}
	p := property.Property{ID: id, TenantID: a.TenantID, Name: in.Name, Street: in.Street, City: in.City,
		Region: in.Region, PostalCode: in.PostalCode, Kind: in.Kind, Synthetic: true, CreatedAt: s.now()}
	if p.Validate() != nil {
		return property.Property{}, s.deny(ctx, a, st)
	}
	return p, s.commit(ctx, a, st, func() error { return s.store.InsertProperty(ctx, p, a.UserID) })
}

// UpdateProperty changes a property's name, address, kind or archived.
func (s *Service) UpdateProperty(ctx context.Context, a authz.Actor, id string, in PropertyInput) (property.Property, error) {
	p, err := load(ctx, s, a, ObjectProperty, id, func() (property.Property, error) { return s.store.GetProperty(ctx, a.TenantID, id) })
	if err != nil {
		return property.Property{}, err
	}
	st := step{action: ActionPropertyUpdate, objType: ObjectProperty, objID: id, class: phiguard.P0, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Property{}, err
	}
	p.Name, p.Street, p.City, p.Region, p.PostalCode, p.Kind, p.Archived = in.Name, in.Street, in.City, in.Region, in.PostalCode, in.Kind, in.Archived
	if p.Validate() != nil {
		return property.Property{}, s.deny(ctx, a, st)
	}
	return p, s.commit(ctx, a, st, func() error { return s.store.UpdateProperty(ctx, p) })
}

// GetProperty returns one property and its units.
func (s *Service) GetProperty(ctx context.Context, a authz.Actor, id string) (property.Property, []property.Unit, error) {
	p, err := load(ctx, s, a, ObjectProperty, id, func() (property.Property, error) { return s.store.GetProperty(ctx, a.TenantID, id) })
	if err != nil {
		return property.Property{}, nil, err
	}
	if err := s.allow(ctx, a, step{objType: ObjectProperty, objID: id, class: phiguard.P0, act: authz.ActionRead, hidden: true}); err != nil {
		return property.Property{}, nil, err
	}
	units, err := s.store.ListUnits(ctx, a.TenantID, id)
	if err != nil {
		return property.Property{}, nil, ErrInternal
	}
	return p, units, nil
}

// ListProperties returns every property of the business.
func (s *Service) ListProperties(ctx context.Context, a authz.Actor) ([]property.Property, error) {
	if err := s.allow(ctx, a, step{objType: ObjectProperty, class: phiguard.P0, act: authz.ActionRead, hidden: true}); err != nil {
		return nil, err
	}
	out, err := s.store.ListProperties(ctx, a.TenantID)
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

// UnitInput is what the office enters for a unit. Status may be vacant or
// offline; occupied is set only by a lease.
type UnitInput struct {
	Label                                      string
	Bedrooms, Bathrooms, HalfBaths, SquareFeet int
	MarketRent                                 payments.Money
	Status                                     property.UnitStatus
}

// CreateUnit adds a unit to a property. P0: admin only.
func (s *Service) CreateUnit(ctx context.Context, a authz.Actor, propertyID string, in UnitInput) (property.Unit, error) {
	if _, err := load(ctx, s, a, ObjectProperty, propertyID, func() (property.Property, error) {
		return s.store.GetProperty(ctx, a.TenantID, propertyID)
	}); err != nil {
		return property.Unit{}, err
	}
	id, err := newID()
	if err != nil {
		return property.Unit{}, err
	}
	st := step{action: ActionUnitCreate, objType: ObjectUnit, objID: id, class: phiguard.P0, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Unit{}, err
	}
	if in.Status == "" {
		in.Status = property.Vacant
	}
	u := property.Unit{ID: id, TenantID: a.TenantID, PropertyID: propertyID, Label: in.Label, Bedrooms: in.Bedrooms,
		Bathrooms: in.Bathrooms, HalfBaths: in.HalfBaths, SquareFeet: in.SquareFeet, MarketRent: in.MarketRent,
		Status: in.Status, Synthetic: true, CreatedAt: s.now()}
	if u.Status == property.Occupied || u.Validate() != nil {
		return property.Unit{}, s.deny(ctx, a, st)
	}
	return u, s.commit(ctx, a, st, func() error { return s.store.InsertUnit(ctx, u, a.UserID) })
}

// UpdateUnit changes a unit. Its status can move between vacant and
// offline; an occupied unit keeps its status until its lease ends.
func (s *Service) UpdateUnit(ctx context.Context, a authz.Actor, id string, in UnitInput) (property.Unit, error) {
	u, err := load(ctx, s, a, ObjectUnit, id, func() (property.Unit, error) { return s.store.GetUnit(ctx, a.TenantID, id) })
	if err != nil {
		return property.Unit{}, err
	}
	st := step{action: ActionUnitUpdate, objType: ObjectUnit, objID: id, class: phiguard.P0, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Unit{}, err
	}
	if in.Status == "" {
		in.Status = u.Status
	}
	if (u.Status == property.Occupied) != (in.Status == property.Occupied) {
		return property.Unit{}, s.deny(ctx, a, st)
	}
	u.Label, u.Bedrooms, u.Bathrooms, u.HalfBaths, u.SquareFeet, u.MarketRent, u.Status =
		in.Label, in.Bedrooms, in.Bathrooms, in.HalfBaths, in.SquareFeet, in.MarketRent, in.Status
	if u.Validate() != nil {
		return property.Unit{}, s.deny(ctx, a, st)
	}
	return u, s.commit(ctx, a, st, func() error { return s.store.UpdateUnit(ctx, u) })
}
