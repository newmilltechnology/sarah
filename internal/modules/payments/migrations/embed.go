// Package migrations holds the payments module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 4001-4999. internal/migrate merges every module's
// files with the core's and applies them as one ordered set against a single
// schema_migrations table.
//
// Payments settings are not stored here: they live in the core
// clinic_settings table. The tables hold amounts, opaque processor references
// and idempotency keys only; there is no column for card data.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
