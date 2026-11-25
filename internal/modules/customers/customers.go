// Package customers holds the customer record model of the Customers
// module: the record itself, the sensitivity class of every field, the status
// lifecycle and the validation a record must pass before it is written.
//
// Records are never deleted. There is no delete in this package and no
// function that removes one: a record that leaves use is archived
// (Transition to StatusArchived) and kept for the retention period the tenant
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
// class of its fields, and internal/modules/customers/custapi, which
// publishes the module's boundary and owns the Status and Channel types and
// the lifecycle event names used here.
package customers

import (
	"time"

	"newmill-platform/internal/modules/customers/custapi"
)

// Status is the lifecycle status of a customer record. It is custapi.Status
// itself, not a copy of the type, so the record and the published boundary
// always agree on what a status is.
type Status = custapi.Status

// The statuses a customer record can hold, named here for callers of this
// package. The values belong to custapi and cannot drift from it.
const (
	// StatusActive means the customer is currently active.
	StatusActive = custapi.StatusActive
	// StatusInactive means the customer is no longer active and may return.
	StatusInactive = custapi.StatusInactive
	// StatusArchived means the record is closed and read-only. It is kept,
	// never deleted, and may be reactivated.
	StatusArchived = custapi.StatusArchived
)

// ContactPrefs says how a customer may be reached. Channels lists the reminder
// channels the customer agrees to; an empty or missing list means no reminders.
// AllowVoicemail says whether a voicemail may be left on a call to the customer,
// including a call about a reminder.
//
// Only the kind of channel is held here. An address, handle or number lives on
// the Customer itself, never in ContactPrefs.
type ContactPrefs struct {
	Channels       []custapi.Channel
	AllowVoicemail bool
}

// EmergencyContact is who to reach in an emergency. Name and Relationship
// describe the person; Phone is the number to call.
//
// All three are P1 personal data: never log them and never put them in an error.
type EmergencyContact struct {
	Name         string
	Relationship string
	Phone        string
}

// Customer is one customer record.
//
// ID and TenantID are uuid strings. DateOfBirth is a date only: carry no time
// of day and treat it as a calendar day. ArchivedAt is nil while the record is
// in use and holds the moment it was archived. Synthetic must be true in this
// version, per the Synthetic-Data Rule v1.
//
// Every field's sensitivity class is registered with phiguard by
// RegisterFields; see FieldNames for the registered names.
type Customer struct {
	ID               string // uuid
	TenantID         string // uuid
	LegalName        string
	GivenName        string
	MiddleName       string
	FamilyName       string
	Suffix           string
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
	ErasedAt         *time.Time // nil unless the record was erased (custsvc Erase)
	Synthetic        bool
}
