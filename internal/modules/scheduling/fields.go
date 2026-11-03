package scheduling

import "newmill-platform/internal/phiguard"

// Field name prefixes used with phiguard. Each registered name is the prefix
// for its type plus the field name in snake_case.
const (
	appointmentPrefix     = "scheduling.appointment."
	schedulePrefix        = "scheduling.schedule."
	appointmentTypePrefix = "scheduling.appointment_type."
)

// appointmentFields are the fields of Appointment, in declaration order. Every
// one of them is P1: operational PHI about when a client is expected.
var appointmentFields = []string{
	"id",
	"tenant_id",
	"clinician_id",
	"client_ref",
	"type_id",
	"room_id",
	"series_id",
	"start",
	"end",
	"status",
	"synthetic",
	"created_at",
	"updated_at",
}

// scheduleFields are the fields of Schedule, in declaration order.
var scheduleFields = []string{
	"id",
	"tenant_id",
	"clinician_id",
	"time_zone",
}

// appointmentTypeFields are the fields of AppointmentType, in declaration
// order. An appointment type is tenant configuration, not PHI.
var appointmentTypeFields = []string{
	"id",
	"tenant_id",
	"name",
	"length",
}

// FieldNames returns every field name RegisterFields registers: the appointment
// fields first, then the schedule fields, then the appointment type fields. The
// caller gets a fresh slice and may modify it freely.
func FieldNames() []string {
	names := make([]string, 0, len(appointmentFields)+len(scheduleFields)+len(appointmentTypeFields))
	for _, f := range appointmentFields {
		names = append(names, appointmentPrefix+f)
	}
	for _, f := range scheduleFields {
		names = append(names, schedulePrefix+f)
	}
	for _, f := range appointmentTypeFields {
		names = append(names, appointmentTypePrefix+f)
	}
	return names
}

// RegisterFields records the sensitivity class of every field of this package
// with phiguard: each Appointment field as P1, and each Schedule and
// AppointmentType field as P0. It is idempotent and safe to call more than
// once. FieldNames lists the names it registers.
func RegisterFields() {
	for _, f := range appointmentFields {
		phiguard.Register(appointmentPrefix+f, phiguard.P1)
	}
	for _, f := range scheduleFields {
		phiguard.Register(schedulePrefix+f, phiguard.P0)
	}
	for _, f := range appointmentTypeFields {
		phiguard.Register(appointmentTypePrefix+f, phiguard.P0)
	}
}
