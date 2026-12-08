// Package migrations holds the injectables module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 47001-47999 (suites build, 2026-12-07). Its one
// table is the record kit's (recordkit.TableSQL): references to users and
// other modules' records are ids only, with no foreign key. Nothing is
// deleted.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
