package tasks

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "tasks" || len(m.Requires) != 1 || m.Requires[0] != "documents" || m.Migrations == nil ||
		m.Data == nil || m.Jobs == nil {
		t.Fatalf("tasks module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without the documents service")
	}
	// Data published the owners registry before it refused; Jobs then
	// freezes it and hands back no jobs with no database.
	owners, ok := module.Get[*tasks.Registry](c, wireutil.ServiceTaskOwners)
	if !ok {
		t.Fatal("Data did not publish the owners registry")
	}
	if jobs := m.Jobs(c); len(jobs) != 0 {
		t.Fatalf("jobs %+v", jobs)
	}
	_ = owners
}
