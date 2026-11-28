package portal

import (
	"context"
	"testing"

	"newmill-platform/internal/module"
	portalm "newmill-platform/internal/modules/portal"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// TestPortalModuleWired: the build's portal is the portal module with its
// hooks; its Jobs hook freezes the link purposes it published, and Data
// fails cleanly without the services it needs.
func TestPortalModuleWired(t *testing.T) {
	m := Module()
	if m.Name != "portal" || m.Data == nil || m.Jobs == nil || m.Start == nil || m.Migrations == nil || len(m.Requires) != 2 {
		t.Fatal("portal module hooks")
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("portal wired without customers and scheduling")
	}
	ps := portalm.NewPurposes()
	if err := c.Provide(wireutil.ServicePortalPurposes, ps); err != nil {
		t.Fatal(err)
	}
	if jobs := m.Jobs(c); len(jobs) != 0 || !ps.Frozen() {
		t.Fatal("Jobs did not freeze the purposes")
	}
}

// TestPortalStartRefusals: the Start hook refuses, quietly and without a
// panic, when the portal is not wired, when the address is unset, and
// when it is not a 127.0.0.1 address; and ready refuses without settings.
func TestPortalStartRefusals(t *testing.T) {
	m := Module()
	env := func(m map[string]string) func(string) string {
		return module.EnvFrom(m, wireutil.LegacyEnvKeys...)
	}
	// Not wired: the Start hook finds no portal wiring and serves nothing.
	m.Start(context.Background(), &module.Context{Deps: &server.Deps{}, Env: env(map[string]string{"NEWMILL_PORTAL_ADDR": "127.0.0.1:8444"})})
	// Wired enough to reach the address check.
	c := &module.Context{Deps: &server.Deps{}, Env: env(map[string]string{"NEWMILL_PORTAL_ADDR": "0.0.0.0:8444"})}
	if err := c.Provide(servicePortalWired, &portalWired{}); err != nil {
		t.Fatal(err)
	}
	m.Start(context.Background(), c) // refused address: returns, serves nothing
	// ready refuses without settings.
	if _, _, err := ready(&module.Context{}, &portalWired{}, "https://127.0.0.1:8444", nil, nil, nil); err == nil {
		t.Fatal("Portal without wiring")
	}
}

// The portal listener answers only on 127.0.0.1, as the staff listener.
func TestPortalAddrOK(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8443", "127.0.0.1:1"} {
		if !portalAddrOK(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"0.0.0.0:8444", "192.0.2.1:8444", "localhost:8444", "8444", "127.0.0.2:8443", "127.0.0.1"} {
		if portalAddrOK(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
