// Package migrations holds the mileage module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 22001-22999 (R: core, 2026-11-30). Its tables
// name users and any referenced record only by id, with no foreign key to
// the core's users table or to any module's. A trip's from and to are
// stored sealed. Nothing is deleted: a trip is voided, and a paid trip
// keeps the claim and rate it was paid on.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
