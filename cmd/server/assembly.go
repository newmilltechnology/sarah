//go:build !neutral && !a_neutral && !a_clinic && !a_property && !a_construction && !a_allied && !a_accounting && !a_law && !a_medspa && !a_trades && !a_petcare && !a_fitness && !a_autorepair && !a_homecare && !a_vet && !a_nonprofit && !a_swimschool

package main

import (
	"newmill-platform/internal/assembly/all"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The assembly this server is built with (plan v2, 2026-11-22): with no
// assembly tag, every module, for development. It is the clinic product
// on the Lite core.
func assembly() []module.Module      { return all.Modules() }
func assemblyProfile() build.Profile { return build.Clinic }
func assemblyFull() bool             { return false }
