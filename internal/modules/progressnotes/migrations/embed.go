// Package migrations holds the Progress Notes module's numbered SQL
// migrations for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 19001-19999 (core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, Payments 4001-4999). internal/migrate
// merges every module's files with the core's and applies them as one ordered
// set against a single schema_migrations table, so these run after the
// Client Record module's 1004 and 1005, which created client_notes and gave it
// a format, an appointment and a signed time.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
