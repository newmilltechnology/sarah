package main

import (
	"io/fs"

	"newmill-platform/internal/module"
	coremigrations "newmill-platform/server/migrations"
)

// The build this setup is made for picks, in its own tagged file
// (build_<name>.go): buildMigrations, the tables it migrates; buildSeed,
// the synthetic business it makes; and buildBusiness, what that business
// is called in setup's steps. setup, built with an assembly's tags,
// migrates the core and that assembly's modules only; with no assembly
// tag (development) it migrates every module. Whether the seeded business
// is HIPAA-covered comes from the assembly's core (Full for the clinic),
// never from a flag.

// assemblyMigrations is the core's migrations and those of mods.
func assemblyMigrations(mods []module.Module) (fs.FS, error) {
	return module.Migrations(coremigrations.FS, mods)
}
