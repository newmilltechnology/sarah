//go:build neutral || a_neutral

package main

import (
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The neutral build: the core and the neutral base modules, Lite.
func assembly() []module.Module      { return neutral.Modules() }
func assemblyProfile() build.Profile { return neutral.Profile() }
func assemblyFull() bool             { return neutral.Full() }
