//go:build a_fitness && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/fitness"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The fitness build: the neutral base with training records, Lite.
func assembly() []module.Module      { return fitness.Modules() }
func assemblyProfile() build.Profile { return fitness.Profile() }
func assemblyFull() bool             { return fitness.Full() }
