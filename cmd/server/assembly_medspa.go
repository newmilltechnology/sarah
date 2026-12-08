//go:build a_medspa && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/medspa"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The medspa build: the clinical layer with the injectable log, Full.
func assembly() []module.Module      { return medspa.Modules() }
func assemblyProfile() build.Profile { return medspa.Profile() }
func assemblyFull() bool             { return medspa.Full() }
