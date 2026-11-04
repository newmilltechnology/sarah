// Package clientrecord holds the client record model of the Client Record
// module: the record itself, the sensitivity class of every field, the status
// lifecycle and the validation a record must pass before it is written.
//
// Records are never deleted. There is no delete in this package and no
// function that removes one: a record that leaves use is archived
// (Transition to StatusArchived) and kept for the retention period the clinic
// is bound by, after which the lane decides on disposal outside this code.
// Archive is the end of the line a caller can reach, and even an archived
// record can be reactivated.
//
// Synthetic data only, per the project's Synthetic-Data Rule v1: this version
// accepts no record unless Synthetic is true, so a record that came from
// anywhere else fails Validate. See Validate.
//
// There is no database and no network access in this package. It uses only two
// other packages of the repository: internal/phiguard, for the sensitivity
// class of its fields, and internal/modules/clientrecord/clientapi, which
// publishes the module's boundary and owns the Status and Channel types and
// the lifecycle event names used here.
package clientrecord

import (
	"time"

	"newmill-platform/internal/modules/clientrecord/clientapi"
)

// Status is the lifecycle status of a client record. It is clientapi.Status
// itself, not a copy of the type, so the record and the published boundary
// always agree on what a status is.
type Status = clientapi.Status

// The statuses a client record can hold, named here for callers of this
// package. The values belong to clientapi and cannot drift from it.
const (
	// StatusActive means the client is currently in care.
	StatusActive = clientapi.StatusActive
	// StatusDischarged means the client left care and may return.
	StatusDischarged = clientapi.StatusDischarged
	// StatusArchived means the record is closed and read-only. It is kept,
	// never deleted, and may be reactivated.
	StatusArchived = clientapi.StatusArchived
)

// ContactPrefs says how a client may be reached. Channels lists the reminder
// channels the client agrees to; an empty or missing list means no reminders.
// AllowVoicemail says whether a voicemail may be left on a call to the client,
// including a call about a reminder.
//
// Only the kind of channel is held here. An address, handle or number lives on
// the Client itself, never in ContactPrefs.
type ContactPrefs struct {
	Channels       []clientapi.Channel
	AllowVoicemail bool
}

// EmergencyContact is who to reach in an emergency. Name and Relationship
// describe the person; Phone is the number to call.
//
// All three are P1 PHI: never log them and never put them in an error.
type EmergencyContact struct {
	Name         string
	Relationship string
	Phone        string
}

// Client is one client record.
//
// ID and TenantID are uuid strings. DateOfBirth is a date only: carry no time
// of day and treat it as a calendar day. ArchivedAt is nil while the record is
// in use and holds the moment it was archived. Synthetic must be true in this
// version, per the Synthetic-Data Rule v1.
//
// Every field's sensitivity class is registered with phiguard by
// RegisterFields; see FieldNames for the registered names.
type Client struct {
	ID               string // uuid
	TenantID         string // uuid
	LegalName        string
	PreferredName    string
	Pronouns         string
	DateOfBirth      time.Time // date only
	Phone            string
	Email            string
	AddressLine1     string
	AddressLine2     string
	City             string
	Region           string
	PostalCode       string
	ContactPrefs     ContactPrefs
	EmergencyContact EmergencyContact
	Status           Status
	CreatedAt        time.Time
	UpdatedAt        time.Time
	ArchivedAt       *time.Time // nil until the record is archived
	Synthetic        bool
}
