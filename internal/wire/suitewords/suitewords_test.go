package suitewords

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/schedapi"
)

func start(t *testing.T, b string) (*custsvc.Registry, *schedapi.Layer, error) {
	t.Helper()
	c := &module.Context{Server: module.Server{Build: b}}
	reg, layer := custsvc.NewRegistry(), schedapi.NewLayer()
	if err := c.Provide(custsvc.ServiceRegistry, reg); err != nil {
		t.Fatal(err)
	}
	if err := c.Provide(schedapi.ServiceLayer, layer); err != nil {
		t.Fatal(err)
	}
	return reg, layer, Module().Data(c)
}

func TestWords(t *testing.T) {
	m := Module()
	if m.Name != "suitewords" || len(m.Requires) != 2 || m.Migrations != nil {
		t.Fatalf("module %+v", m)
	}
	reg, layer, err := start(t, "autorepair")
	if err != nil || reg.Words().One != "customer" || layer.Words().Appointment != "Appointment" || layer.Words().Staff != "Technician" {
		t.Fatalf("auto repair words: %v %+v %+v", err, reg.Words(), layer.Words())
	}
	reg, layer, err = start(t, "law")
	if err != nil || reg.Words().One != "client" || layer.Words().Appointment != "Meeting" {
		t.Fatalf("law words: %v %+v %+v", err, reg.Words(), layer.Words())
	}
	// Builds whose words come from elsewhere are left alone, so their own
	// layer can set them.
	for _, b := range []string{"", "clinic", "vet", "construction", "SYNTH"} {
		reg, _, err := start(t, b)
		if err != nil {
			t.Fatalf("%q: %v", b, err)
		}
		if err := reg.SetWords(custsvc.DefaultWords); err != nil {
			t.Fatalf("%q: words already set", b)
		}
	}
}
