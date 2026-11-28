package clinical

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
)

// The module's shape, and Data's clean refusal when the customer record
// is not in the build: the hooks open no connection.
func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "clinical" || len(m.Requires) != 2 || m.Requires[0] != "customers" || m.Requires[1] != "scheduling" ||
		m.Migrations == nil || m.Data == nil {
		t.Fatalf("clinical module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without the customer record")
	}
}
