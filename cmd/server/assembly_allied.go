//go:build a_allied && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/allied"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The allied build: the clinic build without claims, with home exercise programs, Full.
func assembly() []module.Module      { return allied.Modules() }
func assemblyProfile() build.Profile { return allied.Profile() }
func assemblyFull() bool             { return allied.Full() }
