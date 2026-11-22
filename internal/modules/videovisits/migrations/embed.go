// Package migrations holds the Video visits module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 7001-7999. internal/migrate merges every module's
// files with the core's and applies them as one ordered set, so these run
// after the core's and every lower-numbered module's.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
