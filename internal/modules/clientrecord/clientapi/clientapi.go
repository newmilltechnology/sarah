// Package clientapi is the published boundary of the Client Record module.
//
// Other modules, Scheduling first, reach client records only through this
// package and never through the module's tables. The package itself holds no
// database, opens no network connection and calls no core package except
// internal/phiguard and internal/authz.
//
// Access is denied by default: every method of Reader takes a tenant, an
// actor and a client, and an implementation that does not explicitly allow
// that actor to see that client in that tenant refuses. The actor is the
// core's authz.Actor. A client that does not exist and a client the actor may
// not see return the same error, ErrNotFound, so a caller cannot tell the two
// apart.
package clientapi

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Status is the lifecycle status of a client record.
type Status string

const (
	// StatusActive means the client is currently in care.
	StatusActive Status = "active"
	// StatusDischarged means the client left care and may return.
	StatusDischarged Status = "discharged"
	// StatusArchived means the record is closed and read-only.
	StatusArchived Status = "archived"
)

// Channel is a reminder channel a client can be reached on. Only the kind of
// channel is named here: no address, handle or number ever appears in this
// package.
type Channel string

const (
	// ChannelEmail is an email reminder, address held elsewhere.
	ChannelEmail Channel = "email"
	// ChannelSMS is an SMS reminder, number held elsewhere.
	ChannelSMS Channel = "sms"
)

// ClientSummary is what a caller sees of a client without loading the record.
//
// DisplayName is PHI of class P1: never log it and never put it in an error.
// ID is a uuid string.
type ClientSummary struct {
	ID          string
	DisplayName string
	Status      Status
	// LegalName, PreferredName and DateOfBirth tell apart two clients who
	// share a first name, as a scheduler must. P1 PHI, like DisplayName.
	LegalName     string
	PreferredName string
	DateOfBirth   time.Time
}

// Reader is the read side of the Client Record module.
//
// Every implementation checks permission and writes the audit event in the
// core. The actor is the core's authz.Actor. A client that does not exist and
// a client the actor may not see return the same error, ErrNotFound. An empty
// channel slice means the client has no reminders.
type Reader interface {
	// GetClientSummary returns the summary of clientID in tenantID.
	GetClientSummary(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (ClientSummary, error)
	// ReminderChannels returns the channels clientID accepts reminders on.
	ReminderChannels(ctx context.Context, tenantID string, actor authz.Actor, clientID string) ([]Channel, error)
	// IsOnCareTeam reports whether clinicianID is on the care team of clientID.
	IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, clientID string) (bool, error)
}

// Lister is the list side of the Client Record module. Other modules and the
// desktop window use it to see only the clients the actor may see, and only
// their ids, display names and status: no record content and no contact detail.
// Access is denied by default, and an implementation that does not explicitly
// allow the actor to see a client does not include that client in the result.
type Lister interface {
	// ListClientSummaries returns the summaries of the clients in tenantID that
	// actor may see. An empty result is an empty slice.
	ListClientSummaries(ctx context.Context, tenantID string, actor authz.Actor) ([]ClientSummary, error)
}

// ErrNotFound means the client does not exist or must not be revealed to this
// actor. Its phiguard client code is the not-found code and its text carries
// no id and no name.
var ErrNotFound error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
