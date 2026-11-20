package propsvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
)

// RentRun says what one run of the rent job posted.
type RentRun struct {
	Rent     int
	LateFees int
}

// recordJob audits one change a system job made, with no actor user.
func (s *Service) recordJob(ctx context.Context, job authz.SystemJob, tenantID, action, objType, objID, outcome string) error {
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: tenantID, Action: action, ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: job.Source(),
	}); err != nil {
		return ErrInternal
	}
	return nil
}

// PostRent is the rent job for one business on the calendar date today: for
// every active lease it posts the rent of this month and of last month (so
// a missed run catches up), then the late fee of this month when the
// settings and the balance call for one. Each charge is posted once: a
// second run adds nothing. Nothing happens while the module is off.
func (s *Service) PostRent(ctx context.Context, job authz.SystemJob, tenantID string, today time.Time) (RentRun, error) {
	var run RentRun
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) {
		return run, ErrInvalid
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return run, ErrInternal
	}
	if !cfg.Enabled {
		return run, nil
	}
	leases, err := s.store.ActiveLeases(ctx, tenantID)
	if err != nil {
		return run, ErrInternal
	}
	period := property.PeriodOf(today)
	periods := []string{property.PeriodOf(today.AddDate(0, 0, -today.Day())), period}
	post := func(c property.Charge) (bool, error) {
		id, err := newID()
		if err != nil {
			return false, err
		}
		c.ID = id
		switch err := s.store.InsertCharge(ctx, c, ""); {
		case err == nil:
			return true, s.recordJob(ctx, job, tenantID, ActionRentPost, ObjectCharge, id, OutcomeAllowed)
		case errors.Is(err, ErrDuplicate):
			return false, nil
		default:
			_ = s.recordJob(ctx, job, tenantID, ActionRentPost, ObjectLease, c.LeaseID, OutcomeError)
			return false, ErrInternal
		}
	}
	for _, l := range leases {
		for _, p := range periods {
			c, ok := property.RentFor(l, p, s.now())
			if !ok {
				continue
			}
			due, _ := property.DueOn(p, l.DueDay)
			if due.After(today) && p != period {
				continue
			}
			posted, err := post(c)
			if err != nil {
				return run, err
			}
			if posted {
				run.Rent++
			}
		}
		cs, ps, err := s.store.Ledger(ctx, tenantID, l.ID)
		if err != nil {
			return run, ErrInternal
		}
		owed, err := property.Balance(cs, ps)
		if err != nil {
			return run, ErrInternal
		}
		if c, ok := property.LateFeeFor(cfg, l, period, owed, today, s.now()); ok {
			posted, err := post(c)
			if err != nil {
				return run, err
			}
			if posted {
				run.LateFees++
			}
		}
	}
	return run, nil
}
