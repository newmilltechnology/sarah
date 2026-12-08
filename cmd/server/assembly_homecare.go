//go:build a_homecare && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/homecare"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The homecare build: the clinical layer with mileage and staff credentials, Full.
func assembly() []module.Module      { return homecare.Modules() }
func assemblyProfile() build.Profile { return homecare.Profile() }
func assemblyFull() bool             { return homecare.Full() }
