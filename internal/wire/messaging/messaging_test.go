package messaging

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/server"
)

// The module's shape; and without a database the module wires nothing,
// and its alert job is present but does nothing rather than sending
// through a half-built gateway.
func TestMessagingWiredWithoutDatabase(t *testing.T) {
	m := Module()
	if m.Name != messaging.Name || len(m.Requires) != 2 || m.Requires[0] != "customers" || m.Requires[1] != "notifications" ||
		m.Migrations == nil || m.Settings == nil || m.Data == nil || m.Jobs == nil {
		t.Fatalf("messaging module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without the client record and notifications")
	}
	for _, j := range m.Jobs(c) {
		if j.Name == messaging.JobName && j.Run != nil {
			t.Fatal("the alert job runs without its gateway")
		}
	}
}
