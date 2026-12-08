package druglog

import (
	"strings"
	"testing"

	"newmill-platform/internal/module"
	druglogm "newmill-platform/internal/modules/druglog"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != druglogm.ModuleName || strings.Join(m.Requires, ",") != "documents,customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("druglog module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
