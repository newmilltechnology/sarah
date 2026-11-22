// Package migrations holds the Portal module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 8001-8999. internal/migrate merges every
// module's files with the core's and applies them as one ordered set, so
// each file here lands after the core's, Client Record's and Scheduling's.
// The portal refers to customers and appointment types by value only, with no
// foreign key into those modules, so it depends on the core tables alone.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
