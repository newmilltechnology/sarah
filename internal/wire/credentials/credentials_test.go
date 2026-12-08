package credentials

import (
	"testing"

	"newmill-platform/internal/module"
	credentialsm "newmill-platform/internal/modules/credentials"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != credentialsm.ModuleName || len(m.Requires) != 1 || m.Requires[0] != "documents" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("credentials module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
}
