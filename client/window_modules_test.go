package main

import (
	"net/http/httptest"
	"testing"

	"newmill-platform/client/coreclient"
)

func navKeys(me coreclient.Me) []string {
	var out []string
	for _, l := range navFor(me) {
		out = append(out, l.Key)
	}
	return out
}

// The nav comes from the registered modules; a property build does not
// show the clinic modules.
func TestWindowNavFromModules(t *testing.T) {
	if m := windowModules[0]; m.Name != "customers" || !m.Home {
		t.Fatalf("first window module = %q, home %v", m.Name, m.Home)
	}
	clinic := navKeys(coreclient.Me{Build: "clinic"})
	if len(clinic) == 0 || clinic[0] != "clients" {
		t.Fatalf("clinic nav = %v", clinic)
	}
	for _, k := range navKeys(coreclient.Me{Build: "property"}) {
		if k == "clients" || k == "schedule" || k == "estimates" || k == "portal" {
			t.Errorf("property build shows %s", k)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("a module registered twice was accepted")
		}
	}()
	registerWindow(windowModule{Name: "customers", Match: prefixMatch("/x"), Serve: windowModules[0].Serve})
}

func TestPrefixMatch(t *testing.T) {
	m := prefixMatch("/portal")
	for p, want := range map[string]bool{"/portal": true, "/portal/x": true, "/portals": false, "/": false} {
		if got := m(p); got != want {
			t.Errorf("%q = %v", p, got)
		}
	}
	_ = httptest.NewRecorder()
}
