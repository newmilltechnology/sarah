package exercises

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	exercisesm "newmill-platform/internal/modules/exercises"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != exercisesm.ModuleName || strings.Join(m.Requires, ",") != "documents,customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("exercises module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
