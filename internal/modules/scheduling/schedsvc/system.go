package schedsvc

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/phiguard"
)

// Zones gives a clinician's schedule, for its time zone (catalogpg.Store).
type Zones interface {
	ScheduleFor(ctx context.Context, tenantID, clinicianID string) (scheduling.Schedule, bool, error)
}

// UpcomingAppt is one appointment a system job may act on: ids, start,
// status and the clinician's time zone. No client detail.
type UpcomingAppt struct {
	ID          string
	ClientRef   string
	ClinicianID string
	Start       time.Time
	Status      scheduling.Status
	TimeZone    string // IANA; "UTC" when the clinician has no schedule
}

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
	appts, err := s.store.ListForClinician(ctx, tenantID, "", from, to)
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
		zone, ok := tz[a.ClinicianID]
		if !ok {
			zone = "UTC"
			if sched, found, err := zones.ScheduleFor(ctx, tenantID, a.ClinicianID); err == nil && found && sched.TimeZone != "" {
				zone = sched.TimeZone
			}
			tz[a.ClinicianID] = zone
		}
		out = append(out, UpcomingAppt{ID: a.ID, ClientRef: a.ClientRef, ClinicianID: a.ClinicianID, Start: a.Start, Status: a.Status, TimeZone: zone})
	}
	if err := record(outcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}
