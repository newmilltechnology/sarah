package serverwire

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/server"
)

// TestPortalModuleWired: the build's portal is the portal module with its
// hooks; its Jobs hook freezes the link purposes it published, and Data
// fails cleanly without the services it needs.
func TestPortalModuleWired(t *testing.T) {
	m := PortalModuleWired()
	base := PortalModule()
	if m.Name != "portal" || m.Data == nil || m.Jobs == nil || m.Migrations != base.Migrations || len(m.Requires) != len(base.Requires) {
		t.Fatal("portal module hooks")
	}
	found := false
	for _, x := range All() {
		if x.Name == "portal" {
			found = x.Data != nil && x.Jobs != nil
		}
	}
	if !found {
		t.Fatal("All carries the portal without its hooks")
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("portal wired without clientrecord and scheduling")
	}
	ps := portal.NewPurposes()
	if err := c.Provide(ServicePortalPurposes, ps); err != nil {
		t.Fatal(err)
	}
	if jobs := m.Jobs(c); len(jobs) != 0 || !ps.Frozen() {
		t.Fatal("Jobs did not freeze the purposes")
	}
	if _, _, err := (&Wired{ctx: &module.Context{}}).Portal(nil, &server.Deps{}, "", nil, nil, nil); err == nil {
		t.Fatal("Portal without wiring")
	}
}
