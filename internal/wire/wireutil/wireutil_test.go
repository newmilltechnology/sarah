package wireutil

import (
	"net/http"
	"testing"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
)

func TestAddRoutes(t *testing.T) {
	deps := server.Deps{}
	c := &module.Context{Deps: &deps}
	h := func(http.ResponseWriter, *http.Request, authz.Actor) {}
	AddRoutes(c, []apihttp.Route{
		{Pattern: "GET /v1/synth-a", Handler: h},
		{Pattern: "POST /v1/synth-b", Handler: h, MaxBody: 1024},
	})
	if len(deps.Data.Modules) != 2 {
		t.Fatalf("%d routes", len(deps.Data.Modules))
	}
	a, b := deps.Data.Modules[0], deps.Data.Modules[1]
	if a.Pattern != "GET /v1/synth-a" || a.MaxBody != 0 || a.Handler == nil {
		t.Errorf("a %+v", a)
	}
	if b.Pattern != "POST /v1/synth-b" || b.MaxBody != 1024 || b.Handler == nil {
		t.Errorf("b %+v", b)
	}
}

// The legacy list names the portal and TURN keys exactly, and nothing else.
func TestLegacyEnvKeys(t *testing.T) {
	want := []string{"NEWMILL_PORTAL_ADDR", "NEWMILL_TURN_LISTEN", "NEWMILL_TURN_PUBLIC_IP", "NEWMILL_TURN_PORTS"}
	if len(LegacyEnvKeys) != len(want) {
		t.Fatalf("legacy keys = %v", LegacyEnvKeys)
	}
	set := map[string]bool{}
	for _, k := range LegacyEnvKeys {
		set[k] = true
	}
	for _, k := range want {
		if !set[k] {
			t.Fatalf("%s missing from %v", k, LegacyEnvKeys)
		}
	}
	for _, k := range []string{"NEWMILL_DB_DSN", "NEWMILL_FIELD_KEY", "NEWMILL_CLINIC_ID", "NEWMILL_DATA_DIR"} {
		if set[k] {
			t.Errorf("%s may pass", k)
		}
	}
	if EnvPortalAddr != want[0] || EnvTurnListen != want[1] || EnvTurnPublicIP != want[2] || EnvTurnPorts != want[3] {
		t.Error("key names")
	}
}

// The published service names.
func TestServiceNames(t *testing.T) {
	for name, want := range map[string]string{
		ServiceCustomers: "customers.service", ServiceNotes: "clinical.notes", ServiceCareTeam: "clinical.careteam",
		ServiceClaims: "claims.service", ServiceClaimsCoverage: "claims.coverage",
		ServiceNotifications: "notifications", ServiceNotifySender: "notifications.sender",
		ServiceNotifySendLog: "notifications.sendlog", ServicePortalPurposes: "portal.purposes",
		ServiceForms: "forms", ServiceMessaging: "messaging",
		ServiceTasks: "tasks", ServiceTaskOwners: "tasks.owners", DocumentOwnerItem: "tasks.item",
	} {
		if name != want {
			t.Errorf("constant %q, want %q", name, want)
		}
	}
}
