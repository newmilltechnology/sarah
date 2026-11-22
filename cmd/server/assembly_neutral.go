//go:build neutral

package main

import (
	"newmill-platform/internal/module"
	"newmill-platform/internal/serverwire"
)

// assembly is the neutral build: the core and the neutral base modules.
func assembly() []module.Module { return serverwire.Neutral() }
