package serverwire

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
)

// ServiceCustomersDirectory is the name the customers module publishes
// its directory under (who is a customer, found by email or mobile
// number): a service that satisfies customerweb.Directory by shape
// (custapi.Directory does). The customers module's wiring builds the
// customer portal over it (wire/customers); the core imports neither.
const ServiceCustomersDirectory = "customers.directory"

// ServiceCustomersRegistry is the name the customers module publishes
// its registry under; its WordMap is what the build calls its customers
// (the words /v1/me carries).
const ServiceCustomersRegistry = "customers.registry"

// customerWords is the shape the customers registry must have for the
// /v1/me words: the core names no module type.
type customerWords interface {
	WordMap() map[string]string
}

// customerWordFunc returns the server's words reader over the registry
// the customers module published, and reports whether there is one.
func customerWordFunc(c *module.Context) (func(ctx context.Context, tenantID string) map[string]string, bool) {
	reg, ok := module.Get[customerWords](c, ServiceCustomersRegistry)
	if !ok {
		return nil, false
	}
	return func(context.Context, string) map[string]string { return reg.WordMap() }, true
}

// customerWriter is the shape the customers registry must have for the
// /v1/me customer_write answer.
type customerWriter interface {
	MayWriteContact(role authz.Role) bool
}

// customerWriteFunc returns whether a role may create and edit customers,
// over the registry the customers module published, and reports whether
// there is one.
func customerWriteFunc(c *module.Context) (func(authz.Role) bool, bool) {
	reg, ok := module.Get[customerWriter](c, ServiceCustomersRegistry)
	if !ok {
		return nil, false
	}
	return reg.MayWriteContact, true
}
