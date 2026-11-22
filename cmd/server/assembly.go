//go:build !neutral

package main

import (
	"newmill-platform/internal/module"
	"newmill-platform/internal/serverwire"
)

// assembly is the modules this server is built with: every module, unless
// built with -tags neutral (plan v2, 2026-11-22).
func assembly() []module.Module { return serverwire.All() }
