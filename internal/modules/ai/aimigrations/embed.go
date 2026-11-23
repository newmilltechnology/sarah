// Package aimigrations holds the ai module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 20001-20999. No table here has a foreign key
// outside ai: the record a suggestion is about, the person who asked and
// the tenant are referred to by id only.
//
// No column holds content in clear: a suggestion's output is sealed with
// the field key, and the app role may change a sealed output only to blank
// it.
package aimigrations

import "embed"

//go:embed *.sql
var FS embed.FS
