// Package migrations holds the Estimates module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 5001-5999 (core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, progress notes 3001-3999, payments
// 4001-4999). internal/migrate merges every module's files with the core's
// and applies them as one ordered set against a single schema_migrations
// table.
//
// Nothing in these tables is ever deleted: fee entries are retired, an
// issued estimate is superseded by a new one, and a superbill is written
// once.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
