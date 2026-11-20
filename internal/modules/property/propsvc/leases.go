package propsvc

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// LeaseInput is what the office enters for a lease. DueDay 0 takes the
// business's rent due day setting.
type LeaseInput struct {
	UnitID      string
	ResidentIDs []string
	Start       time.Time
	End         *time.Time
	Rent        payments.Money
	Deposit     payments.Money
	DueDay      int
}

// CreateLease saves a draft lease. The unit and every resident must exist.
func (s *Service) CreateLease(ctx context.Context, a authz.Actor, in LeaseInput) (property.Lease, error) {
	id, err := newID()
	if err != nil {
		return property.Lease{}, err
	}
	st := step{action: ActionLeaseCreate, objType: ObjectLease, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Lease{}, err
	}
	if in.DueDay == 0 {
		cfg, err := s.config.Config(ctx, a.TenantID)
		if err != nil {
			return property.Lease{}, ErrInternal
		}
		in.DueDay = cfg.RentDueDay
	}
	l := property.Lease{ID: id, TenantID: a.TenantID, UnitID: in.UnitID, ResidentIDs: append([]string(nil), in.ResidentIDs...),
		Start: in.Start, End: in.End, Rent: in.Rent, Deposit: in.Deposit, DueDay: in.DueDay,
		Status: property.Draft, Synthetic: true, CreatedAt: s.now()}
	if l.Validate() != nil {
		return property.Lease{}, s.deny(ctx, a, st)
	}
	return l, s.commit(ctx, a, st, func() error { return s.store.InsertLease(ctx, l, a.UserID) })
}

// ActivateLease starts a draft lease: the unit becomes occupied. A unit has
// one active lease at a time.
func (s *Service) ActivateLease(ctx context.Context, a authz.Actor, id string) (property.Lease, error) {
	l, err := load(ctx, s, a, ObjectLease, id, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, id) })
	if err != nil {
		return property.Lease{}, err
	}
	st := step{action: ActionLeaseActivate, objType: ObjectLease, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Lease{}, err
	}
	if property.LeaseTransition(l.Status, property.Active) != nil {
		return property.Lease{}, s.deny(ctx, a, st)
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.ActivateLease(ctx, a.TenantID, id) }); err != nil {
		return property.Lease{}, err
	}
	l.Status = property.Active
	return l, nil
}

// EndLease ends a lease on the date given (a draft is dropped). An active
// lease's unit becomes vacant.
func (s *Service) EndLease(ctx context.Context, a authz.Actor, id string, on time.Time) (property.Lease, error) {
	l, err := load(ctx, s, a, ObjectLease, id, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, id) })
	if err != nil {
		return property.Lease{}, err
	}
	st := step{action: ActionLeaseEnd, objType: ObjectLease, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Lease{}, err
	}
	if property.LeaseTransition(l.Status, property.Ended) != nil {
		return property.Lease{}, s.deny(ctx, a, st)
	}
	l.Status, l.EndedOn = property.Ended, &on
	if l.Validate() != nil || on.Before(l.Start) {
		return property.Lease{}, s.deny(ctx, a, st)
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.EndLease(ctx, a.TenantID, id, on) }); err != nil {
		return property.Lease{}, err
	}
	return l, nil
}

// GetLease returns one lease. The read is audited.
func (s *Service) GetLease(ctx context.Context, a authz.Actor, id string) (property.Lease, error) {
	l, err := load(ctx, s, a, ObjectLease, id, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, id) })
	if err != nil {
		return property.Lease{}, err
	}
	st := step{action: ActionLeaseRead, objType: ObjectLease, objID: id, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Lease{}, err
	}
	return l, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeAllowed)
}

// ListLeases returns a unit's leases, or all leases when unitID is empty,
// newest first. The read is audited.
func (s *Service) ListLeases(ctx context.Context, a authz.Actor, unitID string) ([]property.Lease, error) {
	if unitID != "" {
		if _, err := load(ctx, s, a, ObjectUnit, unitID, func() (property.Unit, error) { return s.store.GetUnit(ctx, a.TenantID, unitID) }); err != nil {
			return nil, err
		}
	}
	st := step{action: ActionLeaseRead, objType: ObjectLease, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListLeases(ctx, a.TenantID, unitID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, unitID, OutcomeError)
		return nil, ErrInternal
	}
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, unitID, OutcomeAllowed)
}
