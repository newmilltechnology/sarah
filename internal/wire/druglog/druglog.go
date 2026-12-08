// Package druglog wires the druglog record module into a build: its table, its
// service and its staff routes under /v1/druglog (internal/recordkit/kitwire).
package druglog

import (
	"newmill-platform/internal/module"
	druglogm "newmill-platform/internal/modules/druglog"
	druglogmigrations "newmill-platform/internal/modules/druglog/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the druglog module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(druglogm.Spec(), druglogmigrations.FS, "documents", "customers")
}
