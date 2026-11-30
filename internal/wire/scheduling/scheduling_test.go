package scheduling

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "scheduling" || len(m.Requires) != 1 || m.Requires[0] != "customers" || m.Migrations == nil ||
		m.Data == nil || m.Jobs == nil {
		t.Fatalf("scheduling module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without the client record")
	}
	if jobs := m.Jobs(c); len(jobs) != 0 {
		t.Fatalf("jobs %+v", jobs)
	}
}
