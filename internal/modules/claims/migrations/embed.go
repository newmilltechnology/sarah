// Package migrations holds the Claims module's numbered SQL migrations for
// PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 9001-9999 (reserved for claims). internal/migrate
// merges every module's files with the core's and applies them as one ordered
// set against a single schema_migrations table, so each file here lands after
// every core, Client Record and Scheduling migration.
//
// Tables refer to a client by value only (client_ref, no REFERENCES clause):
// the Claims module must not depend on the Client Record module at the
// database level, as Scheduling does not. Every table has row level security
// forced on and the tenant policy; the application role may never delete,
// except the lines of a draft claim, which an edit replaces.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
