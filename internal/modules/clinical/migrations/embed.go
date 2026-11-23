// Package migrations holds the clinical layer's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// The clinical layer owns versions 18001-18999; internal/migrate merges
// every module's files with the core's and applies them as one ordered set
// in version order against a single schema_migrations table.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
