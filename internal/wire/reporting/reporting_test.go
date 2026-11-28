package reporting

import (
	"testing"

	"newmill-platform/internal/module"
	reportingm "newmill-platform/internal/modules/reporting"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "reporting" || len(m.Requires) != 0 || m.Migrations != nil || m.Settings == nil ||
		m.Data == nil || m.Jobs == nil {
		t.Fatalf("reporting module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err != nil {
		t.Fatalf("Data (no database, stores built lazily): %v", err)
	}
	if _, ok := module.Get[*reportingm.Registry](c, reportingm.ServiceName); !ok {
		t.Fatal("no registry published")
	}
	if len(c.Deps.Data.Modules) == 0 {
		t.Fatal("no routes mounted")
	}
	// Jobs closes the registry.
	if jobs := m.Jobs(c); len(jobs) != 0 {
		t.Fatalf("jobs %+v", jobs)
	}
	reg, _ := module.Get[*reportingm.Registry](c, reportingm.ServiceName)
	if err := reg.Add(reportingm.Report{}); err == nil {
		t.Fatal("Add after Jobs")
	}
}
