package serverwire

import (
	"bytes"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/modules/property/propfield"
)

// The field layer accepts every property phone page and the job list as
// the landing page; PropertyField refuses to run without its parts.
func TestPropertyFieldPagesMount(t *testing.T) {
	f, err := fieldweb.New(fieldweb.Deps{Users: users.NewMemoryStore(), Sessions: session.NewManager(session.NewMemoryStore(), nil),
		Audit: audit.NewWriter(audit.NewMemoryStore()), FieldKey: bytes.Repeat([]byte{0x5a}, 32), // a synthetic test key
		ClinicID: "7e7e7e7e-0000-4000-8000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	routes := propfield.Routes(nil)
	if len(routes) == 0 {
		t.Fatal("no pages")
	}
	for _, rt := range routes {
		if err := f.Handle(rt.Pattern, fieldweb.Handler(rt.Handler)); err != nil {
			t.Errorf("%s: %v", rt.Pattern, err)
		}
	}
	if err := f.SetHome(propfield.Prefix + "jobs"); err != nil {
		t.Errorf("home: %v", err)
	}
	if err := PropertyField(nil, nil, nil); err == nil {
		t.Error("built with no field layer")
	}
	if err := PropertyField(nil, nil, f); err == nil {
		t.Error("built with no pool")
	}
}
