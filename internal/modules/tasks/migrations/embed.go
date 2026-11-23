// Package migrations holds the tasks module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 13001-13999 (core, 2026-11-23). No table here
// has a foreign key into another module's tables: a reference to another
// module's record (an owner, a requester) is an id that module checks.
// Keys to the core's tenants and users stay.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
