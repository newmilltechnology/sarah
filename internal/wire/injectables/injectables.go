// Package injectables wires the injectables record module into a build: its table, its
// service and its staff routes under /v1/injectables (internal/recordkit/kitwire).
package injectables

import (
	"newmill-platform/internal/module"
	injectablesm "newmill-platform/internal/modules/injectables"
	injectablesmigrations "newmill-platform/internal/modules/injectables/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the injectables module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(injectablesm.Spec(), injectablesmigrations.FS, "documents", "customers")
}
