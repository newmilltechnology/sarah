package serverwire

import (
	"context"
	"crypto/rand"
	"testing"

	"newmill-platform/internal/module"
)

// synthDirectory stands in for what the customers module publishes as
// "customers.directory": a value with customerweb.Directory's shape, as
// custapi.Directory has.
type synthDirectory struct{}

func (synthDirectory) Find(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	if address == "synth.customer@example.test" {
		return "SYNTH-cust-1", true, nil
	}
	return "", false, nil
}

func (synthDirectory) Active(ctx context.Context, tenantID, customerID string) (bool, error) {
	return customerID != "SYNTH-gone", nil
}

// finder is the part of customerweb.Directory's shape this test calls;
// the core imports no customer portal code.
type finder interface {
	Find(ctx context.Context, tenantID, channel, address string) (string, bool, error)
}

// synthRegistry stands in for the customers registry: its Words name what
// the build calls its customers.
type synthRegistry struct{}

func (synthRegistry) WordMap() map[string]string {
	return map[string]string{"one": "SYNTH one", "many": "SYNTH many", "former": "SYNTH former", "inactive": "SYNTH inactive"}
}

func synthCustomersModule(withDirectory, withRegistry bool) module.Module {
	return module.Module{Name: "customers", Data: func(c *module.Context) error {
		if withDirectory {
			if err := c.Provide(ServiceCustomersDirectory, synthDirectory{}); err != nil {
				return err
			}
		}
		if withRegistry {
			if err := c.Provide(ServiceCustomersRegistry, synthRegistry{}); err != nil {
				return err
			}
		}
		return nil
	}}
}

func synthKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func synthWire(t *testing.T, mods ...module.Module) *Wired {
	t.Helper()
	w, err := Wire(nil, synthKey(t), nil, mods, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// TestCustomerWordsWiring: /v1/me's words func is set from the customers
// registry when the module is wired, and stays nil when it is not.
func TestCustomerWordsWiring(t *testing.T) {
	w := synthWire(t, synthCustomersModule(true, true))
	if w.Deps.CustomerWords == nil {
		t.Fatal("no words func with the customers registry wired")
	}
	words := w.Deps.CustomerWords(context.Background(), "SYNTH-tenant")
	for _, k := range []string{"one", "many", "former", "inactive"} {
		if words[k] == "" {
			t.Fatalf("words = %v, want a %q", words, k)
		}
	}
	if wNo := synthWire(t); wNo.Deps.CustomerWords != nil {
		t.Fatal("words func set without the customers module")
	}
}

// TestWiredService: the exported reader over the module context finds a
// published service by name and answers false for any other.
func TestWiredService(t *testing.T) {
	w := synthWire(t, synthCustomersModule(true, false))
	v, ok := w.Service(ServiceCustomersDirectory)
	if !ok || v == nil {
		t.Fatal("the published directory is not reachable through Service")
	}
	dir, isDir := v.(finder)
	if !isDir {
		t.Fatal("the directory does not have the directory's shape")
	}
	if id, found, err := dir.Find(context.Background(), "SYNTH-tenant", "email", "synth.customer@example.test"); err != nil || !found || id != "SYNTH-cust-1" {
		t.Fatalf("Find = %q, %v, %v", id, found, err)
	}
	if _, ok := w.Service("customers.nothere"); ok {
		t.Fatal("Service found a name nothing published")
	}
	var nilWired *Wired
	if _, ok := nilWired.Service(ServiceCustomersDirectory); ok {
		t.Fatal("Service on a nil Wired answered true")
	}
}
