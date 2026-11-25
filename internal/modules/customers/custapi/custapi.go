// Package custapi is the published boundary of the Customers module.
//
// Other modules, Scheduling first, reach customer records only through this
// package and never through the module's tables. The package itself holds no
// database, opens no network connection and calls no core package except
// internal/phiguard and internal/authz.
//
// Access is denied by default: every method of Reader takes a tenant, an
// actor and a customer, and an implementation that does not explicitly allow
// that actor to see that customer in that tenant refuses. The actor is the
// core's authz.Actor. A customer that does not exist and a customer the actor may
// not see return the same error, ErrNotFound, so a caller cannot tell the two
// apart.
//
// Care-team membership is not here: it belongs to the clinical layer
// (clinicalapi), since a build without that layer has no care team.
package custapi

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Status is the lifecycle status of a customer record.
type Status string

const (
	// StatusActive means the customer is currently active.
	StatusActive Status = "active"
	// StatusInactive means the customer is no longer active and may return.
	// A layer gives it its own label (Words.InactiveLabel), such as
	// "Discharged" in a clinic.
	StatusInactive Status = "inactive"
	// StatusArchived means the record is closed and read-only.
	StatusArchived Status = "archived"
)

// Channel is a reminder channel a customer can be reached on. Only the kind of
// channel is named here: no address, handle or number ever appears in this
// package.
type Channel string

const (
	// ChannelEmail is an email reminder, address held elsewhere.
	ChannelEmail Channel = "email"
	// ChannelSMS is an SMS reminder, number held elsewhere.
	ChannelSMS Channel = "sms"
)

// Summary is what a caller sees of a customer without loading the record.
//
// DisplayName is personal data of class P1: never log it and never put it in an error.
// ID is a uuid string. For an erased record DisplayName is Words.Former and
// the other names and the date of birth are empty.
type Summary struct {
	ID          string
	DisplayName string
	Status      Status
	// LegalName, PreferredName and DateOfBirth tell apart two customers who
	// share a first name, as a scheduler must. P1 personal data, like DisplayName.
	LegalName     string
	PreferredName string
	DateOfBirth   time.Time
}

// Reader is the read side of the Customers module.
//
// Every implementation checks permission and writes the audit event in the
// core. The actor is the core's authz.Actor. A customer that does not exist and
// a customer the actor may not see return the same error, ErrNotFound. An empty
// channel slice means the customer has no reminders.
type Reader interface {
	// GetSummary returns the summary of customerID in tenantID.
	GetSummary(ctx context.Context, tenantID string, actor authz.Actor, customerID string) (Summary, error)
	// Channels returns the channels customerID accepts reminders on.
	Channels(ctx context.Context, tenantID string, actor authz.Actor, customerID string) ([]Channel, error)
	// Exists runs the same check as GetSummary and returns nil, or
	// ErrNotFound for a customer that is missing or the actor may not see.
	Exists(ctx context.Context, tenantID string, actor authz.Actor, customerID string) error
}

// Lister is the list side of the Customers module. Other modules and the
// desktop window use it to see only the customers the actor may see, and only
// their ids, display names and status: no record content and no contact detail.
// Access is denied by default, and an implementation that does not explicitly
// allow the actor to see a customer does not include that customer in the result.
type Lister interface {
	// ListSummaries returns the summaries of the customers in tenantID that
	// actor may see. An empty result is an empty slice.
	ListSummaries(ctx context.Context, tenantID string, actor authz.Actor) ([]Summary, error)
}

// Address is a customer's postal address. P1 personal data.
type Address struct {
	Line1, Line2, City, Region, PostalCode string
}

// Details is the identifying detail of a customer a document or a claim must
// carry: the legal name, its parts, the date of birth and the address. P1
// personal data: never log it and never put it in an error.
type Details struct {
	LegalName, GivenName, MiddleName, FamilyName, Suffix string
	DateOfBirth                                          time.Time // date only
	Address                                              Address
}

// DetailReader reads a customer's Details, as the actor, with the same
// permission as the whole record (the contact group's read). A missing
// customer and one the actor may not see both return ErrNotFound.
type DetailReader interface {
	GetDetails(ctx context.Context, tenantID string, actor authz.Actor, customerID string) (Details, error)
}

// JobDetailReader reads a customer's Details for a system job that has no
// staff actor (the claims build), audited with the job's Source. Anything not
// there is ErrNotFound.
type JobDetailReader interface {
	GetDetailsForJob(ctx context.Context, job authz.SystemJob, tenantID, customerID string) (Details, error)
}

// Contacts gives a system job the address of an active customer on a
// channel the customer agreed to be reminded on. Anything else is
// ErrNotFound.
type Contacts interface {
	ContactAddress(ctx context.Context, job authz.SystemJob, tenantID, customerID string, ch Channel) (string, error)
}

// Notices gives a system job the address for a notice of a purpose a layer
// registered: email whatever the reminder consent, SMS only with it, active
// customers only. Anything else is ErrNotFound.
type Notices interface {
	NoticeAddress(ctx context.Context, job authz.SystemJob, tenantID, customerID string, ch Channel, purpose string) (string, error)
}

// Directory finds a customer by a contact address and says whether one may
// be served. Find matches an active, not erased customer by email (channel
// "email", either case) or phone (channel "sms") and returns its id. Active
// is status active, not erased, and every registered Eligibility true.
type Directory interface {
	Find(ctx context.Context, tenantID, channel, address string) (string, bool, error)
	Active(ctx context.Context, tenantID, customerID string) (bool, error)
}

// Eligibility is a layer's own rule on whether a customer may be served:
// true allows, false or an error refuses.
type Eligibility func(ctx context.Context, tenantID, customerID string) (bool, error)

// Eraser erases a customer's personal data for good, for a system job. It
// returns ErrEraseNotAllowed when a layer of the build forbids erasing.
type Eraser interface {
	Erase(ctx context.Context, job authz.SystemJob, tenantID, customerID string) error
}

// Words are what a layer calls a customer: One and Many ("client",
// "clients"), Former for the display name of an erased record ("Former
// client"), and InactiveLabel for StatusInactive ("Discharged").
type Words struct {
	One, Many, Former, InactiveLabel string
}

// ErrNotFound means the customer does not exist or must not be revealed to this
// actor. Its phiguard error code is the not-found code and its text carries
// no id and no name.
var ErrNotFound error = &phiguard.ClientError{Code: phiguard.ErrNotFound}

// ErrEraseNotAllowed means a layer of the build forbids erasing customers.
// Its code is the forbidden code and its text names no customer.
var ErrEraseNotAllowed error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
