//go:build a_nonprofit && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/nonprofit"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The nonprofit build: the neutral base with the volunteer rota, Lite.
func assembly() []module.Module      { return nonprofit.Modules() }
func assemblyProfile() build.Profile { return nonprofit.Profile() }
func assemblyFull() bool             { return nonprofit.Full() }
