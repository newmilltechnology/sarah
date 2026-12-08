// Package conflicts wires the conflicts record module into a build: its table, its
// service and its staff routes under /v1/conflicts (internal/recordkit/kitwire).
package conflicts

import (
	"newmill-platform/internal/module"
	conflictsm "newmill-platform/internal/modules/conflicts"
	conflictsmigrations "newmill-platform/internal/modules/conflicts/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the conflicts module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(conflictsm.Spec(), conflictsmigrations.FS, "documents", "customers")
}
