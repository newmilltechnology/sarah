//go:build !neutral

package main

import (
	"newmill-platform/internal/assembly/all"
	"newmill-platform/internal/module"
)

// assembly is the modules this server is built with: every module, unless
// built with -tags neutral (plan v2, 2026-11-22).
func assembly() []module.Module { return all.Modules() }
