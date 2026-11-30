// Package progressnotes is the progress notes module's wiring.
package progressnotes

import (
	"newmill-platform/internal/module"
	progressnotesm "newmill-platform/internal/modules/progressnotes"
	notesmigrations "newmill-platform/internal/modules/progressnotes/migrations"
)

// Module is note drafts, formats and psychotherapy notes.
func Module() module.Module {
	return module.Module{Name: "progressnotes", Requires: []string{"customers", "scheduling"},
		Migrations: notesmigrations.FS, Settings: progressnotesm.Settings}
}
