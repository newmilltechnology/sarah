package inspections

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	inspectionsm "newmill-platform/internal/modules/inspections"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != inspectionsm.ModuleName || strings.Join(m.Requires, ",") != "documents,vehicles" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("inspections module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
