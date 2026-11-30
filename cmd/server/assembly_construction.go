//go:build a_construction && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The construction build: the neutral base, mileage and the construction
// layer, Lite.
func assembly() []module.Module      { return construction.Modules() }
func assemblyProfile() build.Profile { return construction.Profile() }
func assemblyFull() bool             { return construction.Full() }
