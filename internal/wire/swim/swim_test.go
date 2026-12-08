package swim

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/authz"
)

// Whether the module wires at start in each build is core's startup test
// (internal/assembly), which carries the swim school build and the all
// build, both with this module.
func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "swim" || len(m.Requires) != 1 || m.Requires[0] != "customers" || m.Migrations == nil || m.Data == nil {
		t.Fatalf("module %+v", m)
	}
}

func TestCustomersFrom(t *testing.T) {
	check := CustomersFrom(func(_ context.Context, tenantID string, a authz.Actor, id string) (int, error) {
		if tenantID != a.TenantID || id != "seen" {
			return 0, errors.New("no")
		}
		return 1, nil
	})
	a := authz.Actor{TenantID: "t"}
	if check(context.Background(), a, "seen") != nil || check(context.Background(), a, "hidden") == nil {
		t.Fatal("customers check")
	}
}
