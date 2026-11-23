// Package migrations holds the documents module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 11001-11999. No table here has a foreign key
// into another module's tables: an owner is an id that module checks. Keys
// to the core's tenants and users stay.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
