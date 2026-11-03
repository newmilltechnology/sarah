// Package clientapi is the published boundary of the Client Record module.
//
// Other modules, Scheduling first, reach client records only through this
// package and never through the module's tables. The package itself holds no
// database, opens no network connection and calls no core package except
// internal/phiguard.
//
// Access is denied by default: every method of Reader takes a tenant, an
// actor and a client, and an implementation that does not explicitly allow
// that actor to see that client in that tenant refuses. A client that does
// not exist and a client the actor may not see return the same error,
// ErrNotFound, so a caller cannot tell the two apart.
package clientapi

import (
	"context"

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

// Actor is who is asking. It is a placeholder until the security core
// publishes its own actor type, then it is replaced.
type Actor struct {
	UserID string
	Role   string
}

// ClientSummary is what a caller sees of a client without loading the record.
//
// DisplayName is PHI of class P1: never log it and never put it in an error.
// ID is a uuid string.
type ClientSummary struct {
	ID          string
	DisplayName string
	Status      Status
}

// Reader is the read side of the Client Record module.
//
// Every implementation checks permission and writes the audit event in the
// core. A client that does not exist and a client the actor may not see
// return the same error, ErrNotFound. An empty channel slice means the client
// has no reminders.
type Reader interface {
	// GetClientSummary returns the summary of clientID in tenantID.
	GetClientSummary(ctx context.Context, tenantID string, actor Actor, clientID string) (ClientSummary, error)
	// ReminderChannels returns the channels clientID accepts reminders on.
	ReminderChannels(ctx context.Context, tenantID string, actor Actor, clientID string) ([]Channel, error)
	// IsOnCareTeam reports whether clinicianID is on the care team of clientID.
	IsOnCareTeam(ctx context.Context, tenantID string, actor Actor, clinicianID, clientID string) (bool, error)
}

// ErrNotFound means the client does not exist or must not be revealed to this
// actor. Its phiguard client code is the not-found code and its text carries
// no id and no name.
var ErrNotFound error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
