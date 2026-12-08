// Package deadlines wires the deadlines record module into a build: its table, its
// service and its staff routes under /v1/deadlines (internal/recordkit/kitwire).
package deadlines

import (
	"newmill-platform/internal/module"
	deadlinesm "newmill-platform/internal/modules/deadlines"
	deadlinesmigrations "newmill-platform/internal/modules/deadlines/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the deadlines module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(deadlinesm.Spec(), deadlinesmigrations.FS, "documents", "customers")
}
