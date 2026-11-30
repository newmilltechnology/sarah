// Package migrations holds the construction module's numbered SQL
// migrations for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 21001-21999 (R: core, 2026-11-30). Its tables
// name users and customers only by id, with no foreign key to the core's
// users table or to any other module's (core's rule: no foreign keys
// between modules); the tenant is the core's tenants table, as in every
// module. Free text is stored sealed (bytea, internal/fieldcrypt). Nothing
// here is deleted: a site is closed, a hazard cleared, a note removed with
// who removed it, and a saved log's earlier text kept as a revision.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
