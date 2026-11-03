package clientapi

import "time"

// Client lifecycle events published by the Client Record module.
const (
	// EventClientArchived names the archive of a client record.
	EventClientArchived = "client.archived"
	// EventClientDischarged names the discharge of a client.
	EventClientDischarged = "client.discharged"
	// EventClientReactivated names the reactivation of a client.
	EventClientReactivated = "client.reactivated"
)

// ClientEvent is the event a client lifecycle change produces.
//
// It carries ids only, never names and never record content: DisplayName and
// any clinical text stay inside the module.
type ClientEvent struct {
	Name     string
	TenantID string
	ClientID string
	At       time.Time
}
