// Package migrations holds the messaging module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 14001-14999 (assigned by core, 2026-11-23).
// No table here has a foreign key to another module's table: a customer is
// referred to by id only.
//
// A message is never edited or deleted: the app role may only insert and
// read messages.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
