//go:build a_swimschool && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/swimschool"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The swim school build: the neutral base a swim school uses and the swim
// layer, Lite.
func assembly() []module.Module      { return swimschool.Modules() }
func assemblyProfile() build.Profile { return swimschool.Profile() }
func assemblyFull() bool             { return swimschool.Full() }
