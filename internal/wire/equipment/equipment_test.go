package equipment

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	equipmentm "newmill-platform/internal/modules/equipment"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != equipmentm.ModuleName || strings.Join(m.Requires, ",") != "documents,customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("equipment module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
