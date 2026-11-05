// Package migrations holds the Scheduling module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// These files run after the core's and after Client Record's: this module owns
// versions 2001-2999 (the core's server/migrations own 0001-0999 and
// internal/modules/clientrecord owns 1001-1999), and internal/migrate merges
// every module's files with the core's and applies them as one ordered set in
// version order against a single schema_migrations table, so each file here
// lands after every core and Client Record migration has been applied.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
