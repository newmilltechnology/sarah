package customers

import (
	"context"
	"crypto/rand"
	"testing"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/module"
)

// synthDirectory stands in for the customers directory: a value that
// satisfies customerweb.Directory, exactly as custapi.Directory does.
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

func synthContext(t *testing.T, withDirectory bool, dataDir string) *module.Context {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	clinic, _ := ids.NewUUID()
	c := &module.Context{FieldKey: key, Server: module.Server{ClinicID: clinic, DataDir: dataDir}}
	if withDirectory {
		if err := c.Provide(ServiceCustomerDirectory, synthDirectory{}); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// TestCustomerPortalBuilt: with the customers module's directory published
// the customer portal is built; without it, nil. No database: the portal
// is built, never called (the store speaks only when a request runs).
func TestCustomerPortalBuilt(t *testing.T) {
	if p, err := Portal(synthContext(t, true, t.TempDir())); err != nil || p == nil {
		t.Fatalf("customer portal with a directory = %v, %v", p, err)
	}
	// A context that holds no directory means no customer portal.
	if p, err := Portal(synthContext(t, false, t.TempDir())); p != nil || err != nil {
		t.Fatalf("customer portal without a directory = %v, %v", p, err)
	}
	if p, err := Portal(nil); p != nil || err != nil {
		t.Fatalf("customer portal without wiring = %v, %v", p, err)
	}
	// A portal that would send codes needs a data folder for the dev outbox.
	if _, err := Portal(synthContext(t, true, "")); err == nil {
		t.Fatal("customer portal without a data folder")
	}
}
