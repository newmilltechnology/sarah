// Package migrations holds the property module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 10001-10999. internal/migrate reads versions as
// integers, so these run after every module numbered below them. The
// module's settings are not stored here: they live in the core's
// clinic_settings table.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
