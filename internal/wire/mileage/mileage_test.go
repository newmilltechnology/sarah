package mileage

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/mileage"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != mileage.ModuleName || len(m.Requires) != 0 || m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("mileage module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without settings")
	}
}
