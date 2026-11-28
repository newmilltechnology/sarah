package reminders

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "reminders" || len(m.Requires) != 3 || m.Migrations != nil || m.Settings == nil ||
		m.Data == nil || m.Jobs == nil {
		t.Fatalf("reminders module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without the notifications registry")
	}
	// With the registry published, Data registers the reminder wording.
	reg := notify.NewRegistry()
	if err := c.Provide(wireutil.ServiceNotifications, reg); err != nil {
		t.Fatal(err)
	}
	if err := m.Data(c); err != nil {
		t.Fatalf("Data with a registry: %v", err)
	}
	// Jobs gives one job that runs nothing without the services.
	jobs := m.Jobs(c)
	if len(jobs) != 1 || jobs[0].Run != nil {
		t.Fatalf("jobs %+v", jobs)
	}
}
