// Package vehicles wires the vehicles record module into a build: its table, its
// service and its staff routes under /v1/vehicles (internal/recordkit/kitwire).
package vehicles

import (
	"newmill-platform/internal/module"
	vehiclesm "newmill-platform/internal/modules/vehicles"
	vehiclesmigrations "newmill-platform/internal/modules/vehicles/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the vehicles module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(vehiclesm.Spec(), vehiclesmigrations.FS, "documents", "customers")
}
