// Package migrations holds the classes module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 31001-31999 (core, 2026-12-07). Its tables
// name customers, users and levels only by id, with no foreign key to any
// other module's tables. A class is turned off, a session or a seat
// cancelled, never removed.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
