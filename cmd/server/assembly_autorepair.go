//go:build a_autorepair && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/autorepair"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The autorepair build: the neutral base with vehicles, inspections and parts, Lite.
func assembly() []module.Module      { return autorepair.Modules() }
func assemblyProfile() build.Profile { return autorepair.Profile() }
func assemblyFull() bool             { return autorepair.Full() }
