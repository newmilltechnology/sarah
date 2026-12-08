//go:build a_petcare && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/petcare"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The petcare build: the neutral base with boarding, Lite.
func assembly() []module.Module      { return petcare.Modules() }
func assemblyProfile() build.Profile { return petcare.Profile() }
func assemblyFull() bool             { return petcare.Full() }
