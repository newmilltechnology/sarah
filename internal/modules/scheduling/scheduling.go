// Package scheduling holds the scheduling types for clinic appointments: the
// schedule a clinician works on, the kinds of appointment a tenant offers, and
// the appointments themselves.
//
// Privacy: this package never stores a client name, a contact detail or
// clinical text. A client is referred to only by Appointment.ClientRef, the id
// of the client record, which lives in another package. Nothing here holds
// free text about a person.
//
// Times are stored in UTC. A Schedule carries the IANA time zone name the
// clinician works in, so a caller can render an appointment locally.
//
// There is no database and no network access in this package. The only other
// package of this repository it uses is internal/phiguard, for the sensitivity
// class of its fields.
package scheduling

import "time"

// Schedule is one clinician's schedule within a tenant. TimeZone is an IANA
// time zone name, such as "America/New_York"; appointment times themselves are
// still stored in UTC.
type Schedule struct {
	ID          string // uuid
	TenantID    string // uuid
	ClinicianID string // uuid
	TimeZone    string // IANA name
}

// AppointmentType is a kind of appointment a tenant offers, such as an
// intake or a follow-up, with how long it takes.
type AppointmentType struct {
	ID       string // uuid
	TenantID string // uuid
	Name     string
	Length   time.Duration
}

// Appointment is one booked slot on a clinician's schedule.
//
// ClientRef is the id of the client record and nothing else: no client name,
// no contact detail and no clinical text is ever stored on an Appointment or
// anywhere else in this package.
type Appointment struct {
	ID          string // uuid
	TenantID    string // uuid
	ClinicianID string // uuid
	ClientRef   string // uuid of the client record, never client details
	TypeID      string // uuid of the AppointmentType
	RoomID      string // uuid, may be empty when no room is assigned
	SeriesID    string // uuid, may be empty when the appointment is not part of a series
	Start       time.Time
	End         time.Time
	Status      Status
	Synthetic   bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
