//go:build neutral

package main

import (
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/module"
)

// assembly is the neutral build: the core and the neutral base modules.
func assembly() []module.Module { return neutral.Modules() }
