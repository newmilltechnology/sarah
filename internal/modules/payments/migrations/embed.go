// Package migrations holds the payments module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 4001-4999 (core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, progress notes 3001-3999). internal/migrate
// merges every module's files with the core's and applies them as one ordered
// set against a single schema_migrations table.
//
// Clinic settings for payments are not stored here: they live in the core's
// clinic_settings table. The tables hold amounts, opaque processor references
// and idempotency keys only; there is no column for card data.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
