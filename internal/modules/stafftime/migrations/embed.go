// Package migrations holds the staff time module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 12001-12999 (R: core, 2026-11-23). Its tables
// name users only by id, with no foreign key to the core's users table or
// to any module's (core's rule: no foreign keys between modules); the
// tenant is the core's tenants table, as in every module. Nothing here is
// deleted: a punch is edited with the old times kept, a timesheet is
// reopened, and an export is a record.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
