// Package kennels wires the kennels record module into a build: its table, its
// service and its staff routes under /v1/kennels (internal/recordkit/kitwire).
package kennels

import (
	"newmill-platform/internal/module"
	kennelsm "newmill-platform/internal/modules/kennels"
	kennelsmigrations "newmill-platform/internal/modules/kennels/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the kennels module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(kennelsm.Spec(), kennelsmigrations.FS, "documents", "customers")
}
