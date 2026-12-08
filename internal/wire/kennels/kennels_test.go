package kennels

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	kennelsm "newmill-platform/internal/modules/kennels"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != kennelsm.ModuleName || strings.Join(m.Requires, ",") != "documents,customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("kennels module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
