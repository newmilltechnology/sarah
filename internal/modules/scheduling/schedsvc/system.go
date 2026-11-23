package schedsvc

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/phiguard"
)

// Zones and UpcomingAppt are schedapi's, named here for the callers that
// knew them as schedsvc's.
type (
	Zones        = schedapi.Zones
	UpcomingAppt = schedapi.UpcomingAppt
)

// Upcoming returns, to a system job (the reminder run), the booked and
// confirmed appointments of the clinic starting in [from, to), at most
// MaxListSpan long. One audit event is written per call
// (scheduling.appointment.list, object "all", no actor user, the job's
// Source).
func (s *Service) Upcoming(ctx context.Context, job authz.SystemJob, tenantID string, from, to time.Time, zones Zones) ([]UpcomingAppt, error) {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) || zones == nil {
		return nil, ErrInvalid
	}
	record := func(oc outcome) error {
		if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, Action: auditActionList, ObjectType: auditObjectType,
			ObjectID: "all", Outcome: string(oc), Source: job.Source()}); err != nil {
			return &phiguard.ClientError{Code: phiguard.ErrInternal}
		}
		return nil
	}
	if !to.After(from) || to.Sub(from) > MaxListSpan {
		_ = record(outcomeDenied)
		return nil, ErrInvalid
	}
	appts, err := s.store.ListForStaff(ctx, tenantID, "", from, to)
	if err != nil {
		_ = record(outcomeError)
		return nil, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	tz := map[string]string{}
	var out []UpcomingAppt
	for _, a := range appts {
		if a.Status != scheduling.Booked && a.Status != scheduling.Confirmed {
			continue
		}
		if a.Start.Before(from) || !a.Start.Before(to) {
			continue
		}
		zone, ok := tz[a.StaffID]
		if !ok {
			zone = "UTC"
			if sched, found, err := zones.ScheduleFor(ctx, tenantID, a.StaffID); err == nil && found && sched.TimeZone != "" {
				zone = sched.TimeZone
			}
			tz[a.StaffID] = zone
		}
		out = append(out, UpcomingAppt{ID: a.ID, CustomerRef: a.CustomerRef, StaffID: a.StaffID, Start: a.Start, Status: a.Status, TimeZone: zone})
	}
	if err := record(outcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}
