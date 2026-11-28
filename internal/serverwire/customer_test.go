package serverwire

import (
	"context"
	"crypto/rand"
	"testing"

	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/module"
)

// synthDirectory stands in for what the customers module publishes as
// "customers.directory": a value that satisfies customerweb.Directory by
// shape, exactly as custapi.Directory does.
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

// synthRegistry stands in for the customers registry: its Words name what
// the build calls its customers.
type synthRegistry struct{}

func (synthRegistry) Words() map[string]string {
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

// TestCustomerPortalBuilt: with the customers module's directory wired the
// Customer portal is built; without it, nil. No database: the portal is
// built, never called (the store speaks only when a request runs).
func TestCustomerPortalBuilt(t *testing.T) {
	clinic, _ := ids.NewUUID()
	key := synthKey(t)

	w := synthWire(t, synthCustomersModule(true, true))
	p, err := Customer(nil, key, clinic, t.TempDir(), w)
	if err != nil || p == nil {
		t.Fatalf("customer portal with a directory = %v, %v", p, err)
	}

	// A module in the build that publishes no directory (the customers
	// module before its step publishes one) means no customer portal.
	wNone := synthWire(t, synthCustomersModule(false, true))
	if p, err := Customer(nil, key, clinic, t.TempDir(), wNone); p != nil || err != nil {
		t.Fatalf("customer portal without a directory = %v, %v", p, err)
	}
	// A build with no customers module at all: nil, nil.
	wNo := synthWire(t)
	if p, err := Customer(nil, key, clinic, t.TempDir(), wNo); p != nil || err != nil {
		t.Fatalf("customer portal without the customers module = %v, %v", p, err)
	}
	if p, err := Customer(nil, key, clinic, t.TempDir(), nil); p != nil || err != nil {
		t.Fatalf("customer portal without wiring = %v, %v", p, err)
	}
	// A portal that would send codes needs a data folder for the dev outbox.
	if _, err := Customer(nil, key, clinic, "", w); err == nil {
		t.Fatal("customer portal without a data folder")
	}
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
	dir, isDir := v.(customerweb.Directory)
	if !isDir {
		t.Fatal("the directory does not satisfy customerweb.Directory by shape")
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

// Without a portal, property's account pages have nothing to join.
func TestPropertyAccountPagesNeedsPortal(t *testing.T) {
	if PropertyAccountPages(nil, nil, nil) == nil {
		t.Fatal("pages without a customer portal")
	}
}
