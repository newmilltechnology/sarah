// Package workouts wires the workouts record module into a build: its table, its
// service and its staff routes under /v1/workouts (internal/recordkit/kitwire).
package workouts

import (
	"newmill-platform/internal/module"
	workoutsm "newmill-platform/internal/modules/workouts"
	workoutsmigrations "newmill-platform/internal/modules/workouts/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the workouts module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(workoutsm.Spec(), workoutsmigrations.FS, "documents", "customers")
}
