//go:build a_clinic && !a_construction && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The clinic build: the neutral base and the clinical layer, Full.
func assembly() []module.Module      { return clinic.Modules() }
func assemblyProfile() build.Profile { return clinic.Profile() }
func assemblyFull() bool             { return clinic.Full() }
