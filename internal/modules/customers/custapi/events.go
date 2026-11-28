package custapi

import "time"

// Customer lifecycle events published by the Customers module.
const (
	// EventCustomerArchived names the archive of a customer record.
	EventCustomerArchived = "customer.archived"
	// EventCustomerInactivated names a customer made inactive.
	EventCustomerInactivated = "customer.inactivated"
	// EventCustomerReactivated names the reactivation of a customer.
	EventCustomerReactivated = "customer.reactivated"
)

// Event is the event a customer lifecycle change produces.
//
// It carries ids only, never names and never record content: DisplayName and
// any record content stay inside the module.
type Event struct {
	Name     string
	TenantID string
	ClientID string
	At       time.Time
}
