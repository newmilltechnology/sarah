// Package migrations holds the forms module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 15001-15999 (assigned by core, 2026-11-23).
// internal/migrate merges every module's files with the core's and applies
// them as one ordered set against a single schema_migrations table.
//
// The tables reference only the core's tenants table and each other: no
// foreign key reaches another module. Nothing is deleted: a template is
// retired, a version is frozen, a response is voided or amended, and a
// signature is written once.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
