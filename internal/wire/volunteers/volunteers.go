// Package volunteers wires the volunteers record module into a build: its table, its
// service and its staff routes under /v1/volunteers (internal/recordkit/kitwire).
package volunteers

import (
	"newmill-platform/internal/module"
	volunteersm "newmill-platform/internal/modules/volunteers"
	volunteersmigrations "newmill-platform/internal/modules/volunteers/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the volunteers module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(volunteersm.Spec(), volunteersmigrations.FS, "documents", "customers")
}
