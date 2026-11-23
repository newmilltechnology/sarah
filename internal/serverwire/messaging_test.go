package serverwire

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/server"
)

// Without a database the messaging module wires nothing, and its alert job
// is present but does nothing rather than sending through a half-built
// gateway.
func TestMessagingWiredWithoutDatabase(t *testing.T) {
	if !module.Has(All(), messaging.Name) {
		t.Fatal("messaging is not in the full build")
	}
	for _, j := range testJobs(server.Deps{}) {
		if j.Name == messaging.JobName && j.Run != nil {
			t.Fatal("the alert job runs without its gateway")
		}
	}
}
