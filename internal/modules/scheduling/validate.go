package scheduling

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// MaxLength is the longest appointment this package accepts.
const MaxLength = 8 * time.Hour

// ErrInvalidAppointment is the error every Validate failure reports; test for
// it with errors.Is. The message names the offending field and never its
// value, so a validation error is safe to log or to show to a client.
var ErrInvalidAppointment = errors.New("scheduling: invalid appointment")

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal form of a uuid,
// in either case. It uses only the standard library.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// isUUID reports whether s is a well-formed uuid string.
func isUUID(s string) bool {
	return uuidPattern.MatchString(s)
}

// fieldErr names the bad field and why it is bad. It never takes the field's
// value, so a value cannot ride into a log or a client error.
func fieldErr(field, why string) error {
	return fmt.Errorf("%w: field %s: %s", ErrInvalidAppointment, field, why)
}

// inUTC reports whether t is in UTC. A time built with a fixed zone of offset
// zero is not UTC and is refused.
func inUTC(field string, t time.Time) error {
	if t.Location() != time.UTC {
		return fieldErr(field, "must be UTC")
	}
	return nil
}

// namedID is a field name paired with its value, for the id checks below.
type namedID struct {
	field string
	value string
}

// Validate reports whether the appointment is well formed, or an error naming
// the first bad field and why. The error never carries a field value.
//
// The checks are: id, tenant_id, clinician_id, client_ref and type_id are set
// and well-formed uuids; room_id and series_id may be empty, and when set must
// be well-formed uuids; status is one of the six known statuses; start and end
// are both in UTC; end is after start; and the appointment is at most MaxLength
// long.
func (a Appointment) Validate() error {
	for _, id := range []namedID{
		{"id", a.ID},
		{"tenant_id", a.TenantID},
		{"clinician_id", a.ClinicianID},
		{"client_ref", a.ClientRef},
		{"type_id", a.TypeID},
	} {
		if !isUUID(id.value) {
			return fieldErr(id.field, "must be a uuid")
		}
	}
	for _, id := range []namedID{
		{"room_id", a.RoomID},
		{"series_id", a.SeriesID},
	} {
		if id.value == "" {
			continue
		}
		if !isUUID(id.value) {
			return fieldErr(id.field, "must be empty or a uuid")
		}
	}
	if !a.Status.valid() {
		return fieldErr("status", "must be one of the known statuses")
	}
	if err := inUTC("start", a.Start); err != nil {
		return err
	}
	if err := inUTC("end", a.End); err != nil {
		return err
	}
	if !a.End.After(a.Start) {
		return fieldErr("end", "must be after start")
	}
	if a.End.Sub(a.Start) > MaxLength {
		return fieldErr("end", "must be no more than 8h after start")
	}
	return nil
}
