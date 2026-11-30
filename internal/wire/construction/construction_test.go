package construction

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/construction"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != construction.ModuleName || len(m.Requires) != 1 || m.Requires[0] != documents.Name ||
		m.Migrations == nil || m.Data == nil {
		t.Fatalf("construction module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without settings")
	}
}
