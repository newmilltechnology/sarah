package parts

import (
	"testing"

	"newmill-platform/internal/module"
	partsm "newmill-platform/internal/modules/parts"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != partsm.ModuleName || len(m.Requires) != 1 || m.Requires[0] != "documents" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("parts module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
