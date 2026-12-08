// Package migrations holds the swim lessons module's numbered SQL
// migrations for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module asks for versions 62001-62999 (proposed by the swim school
// thread, 2026-12-07; 60001-60999 is held for a phone module, and the
// modules thread numbers from 26001 up). Core confirms the range at merge.
// Its tables name customers by id only, with no foreign key to any other
// module's tables. Marks and moves are only ever added.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
