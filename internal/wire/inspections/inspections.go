// Package inspections wires the inspections record module into a build: its table, its
// service and its staff routes under /v1/inspections (internal/recordkit/kitwire).
package inspections

import (
	"newmill-platform/internal/module"
	inspectionsm "newmill-platform/internal/modules/inspections"
	inspectionsmigrations "newmill-platform/internal/modules/inspections/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the inspections module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(inspectionsm.Spec(), inspectionsmigrations.FS, "documents", "vehicles")
}
