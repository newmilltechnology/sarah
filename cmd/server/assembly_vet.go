//go:build a_vet && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/vet"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The vet build: the clinical layer with the drug log and boarding, Lite.
func assembly() []module.Module      { return vet.Modules() }
func assemblyProfile() build.Profile { return vet.Profile() }
func assemblyFull() bool             { return vet.Full() }
