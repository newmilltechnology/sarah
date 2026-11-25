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
	// StatusDischarged means the customer is no longer active and may return.
	StatusDischarged Status = "discharged"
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
// ID is a uuid string.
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
	// IsOnCareTeam reports whether clinicianID is on the care team of customerID.
	IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, customerID string) (bool, error)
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

// ErrNotFound means the customer does not exist or must not be revealed to this
// actor. Its phiguard error code is the not-found code and its text carries
// no id and no name.
var ErrNotFound error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
