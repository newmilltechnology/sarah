//go:build a_trades && !neutral && !a_neutral

package main

import (
	"newmill-platform/internal/assembly/trades"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The trades build: the neutral base with the customer equipment register, Lite.
func assembly() []module.Module      { return trades.Modules() }
func assemblyProfile() build.Profile { return trades.Profile() }
func assemblyFull() bool             { return trades.Full() }
