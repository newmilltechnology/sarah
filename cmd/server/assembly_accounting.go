//go:build a_accounting && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/accounting"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The accounting build: the neutral base with engagement deadlines, Lite.
func assembly() []module.Module      { return accounting.Modules() }
func assemblyProfile() build.Profile { return accounting.Profile() }
func assemblyFull() bool             { return accounting.Full() }
