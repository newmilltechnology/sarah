package serverwire

import (
	"context"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/telehealth/visitsvc"
)

// appointmentGetter is the one Scheduling store method telehealth needs.
// schedpg.Store and schedsvc.MemoryStore both have it.
type appointmentGetter interface {
	Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error)
}

// telehealthAppointments lets the telehealth visit service read Scheduling's
// appointments without the telehealth module importing Scheduling. It passes
// ids, times and the clinician through; an appointment counts as bookable
// for a video visit only while it is booked or confirmed.
type telehealthAppointments struct {
	store appointmentGetter
}

var (
	_ visitsvc.AppointmentReader = telehealthAppointments{}
	_ appointmentGetter          = (*schedpg.Store)(nil)
)

// Appointment implements visitsvc.AppointmentReader.
func (t telehealthAppointments) Appointment(ctx context.Context, tenantID, apptID string) (visitsvc.Appointment, bool, error) {
	a, ok, err := t.store.Get(ctx, tenantID, apptID)
	if err != nil || !ok {
		return visitsvc.Appointment{}, false, err
	}
	return visitsvc.Appointment{
		ID:          a.ID,
		TenantID:    a.TenantID,
		ClinicianID: a.ClinicianID,
		ClientRef:   a.ClientRef,
		Start:       a.Start,
		End:         a.End,
		Bookable:    a.Status == scheduling.Booked || a.Status == scheduling.Confirmed,
		Synthetic:   a.Synthetic,
	}, true, nil
}
