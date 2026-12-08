//go:build a_law && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/law"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The law build: the neutral base with matter deadlines and the conflict check, Lite.
func assembly() []module.Module      { return law.Modules() }
func assemblyProfile() build.Profile { return law.Profile() }
func assemblyFull() bool             { return law.Full() }
