// Package migrations holds the notifications gateway's numbered SQL
// migrations for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 6001-6999 (the core's server/migrations own
// 0001-0999, Client Record 1001-1999, Scheduling 2001-2999). internal/migrate
// merges every module's files with the core's and applies them as one ordered
// set, so each file here lands after the core's tenants table exists.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
