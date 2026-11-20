package portalwire

import (
	"context"
	"errors"
	"sort"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/modules/scheduling/schedsvc"
)

// Catalog is the part of the Scheduling catalog the booking page reads
// (catalogpg).
type Catalog interface {
	ScheduleFor(ctx context.Context, tenantID, clinicianID string) (scheduling.Schedule, bool, error)
	AppointmentTypes(ctx context.Context, tenantID string) ([]scheduling.AppointmentType, error)
}

// Free is the Scheduling slots finder (slots.Finder).
type Free interface {
	Free(ctx context.Context, tenantID, clinicianID string, loc *time.Location, from, to time.Time, length, step time.Duration) ([]availability.Interval, error)
}

// Limits of the public booking page.
const (
	// OpeningStep is the grid openings start on, in the clinic's time.
	OpeningStep = 30 * time.Minute
	// MaxOpenings is the most openings one page lists.
	MaxOpenings = 60
)

// Openings lists a clinic's free slots for the public booking page: every
// enabled clinician with a schedule, for every appointment type, from the
// Scheduling module's slots finder, which reads free and busy time only.
type Openings struct {
	Staff   users.Lister
	Catalog Catalog
	Slots   Free
}

var _ portal.Openings = Openings{}

// Openings implements portal.Openings. It returns at most MaxOpenings, by
// start.
func (o Openings) Openings(ctx context.Context, tenantID string, from, to time.Time) ([]portal.Opening, error) {
	if o.Staff == nil || o.Catalog == nil || o.Slots == nil {
		return nil, errors.New("portalwire: openings need staff, catalog and slots")
	}
	staff, err := o.Staff.ListByTenant(ctx, tenantID)
	if err != nil {
		return nil, errors.New("portalwire: list staff")
	}
	types, err := o.Catalog.AppointmentTypes(ctx, tenantID)
	if err != nil {
		return nil, errors.New("portalwire: list appointment types")
	}
	var out []portal.Opening
	for _, u := range staff {
		if u.Role != authz.RoleClinician || u.DisabledAt != nil {
			continue
		}
		sched, ok, err := o.Catalog.ScheduleFor(ctx, tenantID, u.ID)
		if err != nil {
			return nil, errors.New("portalwire: read schedule")
		}
		if !ok {
			continue
		}
		loc, err := time.LoadLocation(sched.TimeZone)
		if err != nil {
			continue
		}
		for _, typ := range types {
			if typ.Length <= 0 || typ.Length > scheduling.MaxLength {
				continue
			}
			// A slot starting before to may end after it.
			free, err := o.Slots.Free(ctx, tenantID, u.ID, loc, from, to.Add(typ.Length), typ.Length, OpeningStep)
			if err != nil {
				return nil, errors.New("portalwire: find free slots")
			}
			for _, iv := range free {
				if iv.Start.Before(from) || !iv.Start.Before(to) {
					continue
				}
				out = append(out, portal.Opening{ClinicianID: u.ID, ClinicianName: u.DisplayName, TypeID: typ.ID,
					TypeName: typ.Name, Start: iv.Start, End: iv.End, Location: loc})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	if len(out) > MaxOpenings {
		out = out[:MaxOpenings]
	}
	return out, nil
}

// Booker books confirmed requests through the Scheduling service, as the
// staff member confirming, so Scheduling checks and audits the booking.
type Booker struct {
	Schedule *schedsvc.Service
	Clock    func() time.Time
}

var _ portal.Booker = Booker{}

// Book implements portal.Booker.
func (b Booker) Book(ctx context.Context, a authz.Actor, r portal.BookingRequest, clientID, apptID string) error {
	if b.Schedule == nil {
		return portal.ErrInternal
	}
	now := time.Now()
	if b.Clock != nil {
		now = b.Clock()
	}
	_, err := b.Schedule.Book(ctx, a, scheduling.Appointment{
		ID: apptID, TenantID: a.TenantID, ClinicianID: r.ClinicianID, ClientRef: clientID, TypeID: r.AppointmentTypeID,
		Start: r.Start, End: r.End, Status: scheduling.Booked, Synthetic: true, CreatedAt: now, UpdatedAt: now,
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, schedsvc.ErrConflict):
		return portal.ErrConflict
	case errors.Is(err, schedsvc.ErrNotFound), errors.Is(err, schedsvc.ErrInvalid):
		return portal.ErrBadRequest
	default:
		return portal.ErrInternal
	}
}

// Cancel implements portal.Booker.
func (b Booker) Cancel(ctx context.Context, a authz.Actor, apptID string) error {
	if b.Schedule == nil {
		return portal.ErrInternal
	}
	_, err := b.Schedule.Cancel(ctx, a, apptID)
	return err
}
