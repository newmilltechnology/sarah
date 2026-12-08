// Package equipment wires the equipment record module into a build: its table, its
// service and its staff routes under /v1/equipment (internal/recordkit/kitwire).
package equipment

import (
	"newmill-platform/internal/module"
	equipmentm "newmill-platform/internal/modules/equipment"
	equipmentmigrations "newmill-platform/internal/modules/equipment/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the equipment module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(equipmentm.Spec(), equipmentmigrations.FS, "documents", "customers")
}
