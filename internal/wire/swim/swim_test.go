package swim

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/all"
	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	"newmill-platform/internal/serverwire"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "swim" || len(m.Requires) != 1 || m.Migrations == nil || m.Data == nil {
		t.Fatalf("module %+v", m)
	}
}

// The module wires at start with every other module, in each build, as
// the server would (core's startup test, with this module in the list).
func TestWiresAtStart(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://synth@127.0.0.1:1/synth?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	key := make([]byte, 32)
	for _, a := range []struct {
		mods    []module.Module
		profile build.Profile
	}{{all.Modules(), build.Clinic}, {clinic.Modules(), clinic.Profile()}, {property.Modules(), property.Profile()},
		{construction.Modules(), construction.Profile()}, {neutral.Modules(), neutral.Profile()}} {
		mods := append(append([]module.Module{}, a.mods...), Module())
		if _, err := serverwire.Wire(pool, key, nil, mods, map[string]string{"NEWMILL_BUILD": a.profile.Name()}); err != nil {
			t.Errorf("%s: the server would stop at start: %v", a.profile, err)
		}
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
