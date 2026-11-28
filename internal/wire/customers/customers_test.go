package customers

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// The module's shape, and what Data leaves behind with no database: the
// stores are lazy, so the service is published and the routes mounted
// without any connection being opened.
func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "customers" || len(m.Requires) != 0 || m.Migrations == nil || m.Settings != nil || m.Data == nil {
		t.Fatalf("customers module %+v", m)
	}
	deps := &server.Deps{}
	c := &module.Context{Deps: deps}
	if err := m.Data(c); err != nil {
		t.Fatal(err)
	}
	if _, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers); !ok {
		t.Fatal("Data did not publish the client record service")
	}
	if len(deps.Data.Modules) == 0 {
		t.Fatal("Data mounted no routes")
	}
}
