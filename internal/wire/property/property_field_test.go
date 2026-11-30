package property

import (
	"bytes"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/build"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/modules/property/propfield"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/server"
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
	if err := PropertyField(nil, nil, nil, nil, nil); err == nil {
		t.Error("built with no field layer")
	}
	if err := PropertyField(nil, nil, f, nil, nil); err == nil {
		t.Error("built with no pool")
	}
}

// The rent job joins the server's jobs only in a property build, and has
// no Run without a database.
func TestPropertyRentJob(t *testing.T) {
	j := PropertyRentJob(nil, server.Deps{}, nil)
	if j.Name != PropertyRentJobName || j.Every < server.MinJobInterval || j.Run != nil {
		t.Errorf("job %+v", j)
	}
	has := func(jobs []server.Job) bool {
		for _, j := range jobs {
			if j.Name == PropertyRentJobName {
				return true
			}
		}
		return false
	}
	if has(testJobs(server.Deps{})) {
		t.Error("rent job in a clinic build")
	}
	if !has(testJobs(server.Deps{Build: build.Property})) {
		t.Error("no rent job in a property build")
	}
	if e := PropertyEraseJob(nil, server.Deps{}, nil); e.Name != propsvc.EraseJobName || e.Every < server.MinJobInterval || e.Run != nil {
		t.Errorf("erase job %+v", e)
	}
	names := map[string]bool{}
	for _, j := range testJobs(server.Deps{Build: build.Property}) {
		names[j.Name] = true
	}
	if !names[propsvc.EraseJobName] {
		t.Error("no erase job in a property build")
	}
}
