package stafftime

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/stafftime"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != stafftime.ModuleName || len(m.Requires) != 0 || m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("stafftime module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without settings")
	}
}
