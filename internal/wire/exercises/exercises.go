// Package exercises wires the exercises record module into a build: its table, its
// service and its staff routes under /v1/exercises (internal/recordkit/kitwire).
package exercises

import (
	"newmill-platform/internal/module"
	exercisesm "newmill-platform/internal/modules/exercises"
	exercisesmigrations "newmill-platform/internal/modules/exercises/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the exercises module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(exercisesm.Spec(), exercisesmigrations.FS, "documents", "customers")
}
