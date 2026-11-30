package payments

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "payments" || m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("payments module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without a database")
	}
	if _, ok := module.Get[*paysvc.Service](c, paysvc.ServiceName); ok {
		t.Fatal("a failed Data published a service")
	}
}
