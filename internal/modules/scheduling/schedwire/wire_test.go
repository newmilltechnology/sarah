package schedwire_test

import (
	"testing"

	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/modules/scheduling/availpg"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
)

// The checks are the var lines below. Each assignment is to the blank
// identifier, so the package only compiles when the concrete type satisfies the
// interface.

// The PostgreSQL appointment store fits the service's Store and slots' Booked.
var _ schedsvc.Store = (*schedpg.Store)(nil)
var _ slots.Booked = (*schedpg.Store)(nil)

// The PostgreSQL availability store fits slots' Hours.
var _ slots.Hours = (*availpg.Store)(nil)

// The PostgreSQL policy source fits the service's Policies.
var _ schedsvc.Policies = (*pgpolicy.Source)(nil)

// The in-memory appointment store fits the service's Store and slots' Booked.
var _ schedsvc.Store = (*schedsvc.MemoryStore)(nil)
var _ slots.Booked = (*schedsvc.MemoryStore)(nil)

// TestWiringCompiles is empty: the checks are the var lines above it.
func TestWiringCompiles(t *testing.T) {
}
