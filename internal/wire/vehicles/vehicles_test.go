package vehicles

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	vehiclesm "newmill-platform/internal/modules/vehicles"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != vehiclesm.ModuleName || strings.Join(m.Requires, ",") != "documents,customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("vehicles module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
