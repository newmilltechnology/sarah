//go:build a_property && !a_clinic && !a_construction && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The property build: the neutral base and the property layer, Lite.
func assembly() []module.Module      { return property.Modules() }
func assemblyProfile() build.Profile { return property.Profile() }
func assemblyFull() bool             { return property.Full() }
