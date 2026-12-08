// Package parts wires the parts record module into a build: its table, its
// service and its staff routes under /v1/parts (internal/recordkit/kitwire).
package parts

import (
	"newmill-platform/internal/module"
	partsm "newmill-platform/internal/modules/parts"
	partsmigrations "newmill-platform/internal/modules/parts/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the parts module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(partsm.Spec(), partsmigrations.FS, "documents")
}
