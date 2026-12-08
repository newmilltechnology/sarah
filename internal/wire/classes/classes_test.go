package classes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/module"
	cls "newmill-platform/internal/modules/classes"
	"newmill-platform/internal/serverwire"
	"newmill-platform/internal/wire/wireutil"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != cls.ModuleName || len(m.Requires) != 1 || m.Migrations == nil || m.Data == nil {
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
	}{{clinic.Modules(), clinic.Profile()}, {property.Modules(), property.Profile()},
		{construction.Modules(), construction.Profile()}, {neutral.Modules(), neutral.Profile()}} {
		mods := append(append([]module.Module{}, a.mods...), Module())
		if _, err := serverwire.Wire(pool, key, nil, mods, map[string]string{"NEWMILL_BUILD": a.profile.Name()}); err != nil {
			t.Errorf("%s: the server would stop at start: %v", a.profile, err)
		}
	}
}

func TestStaffFrom(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	byID := map[string]users.User{
		"tech":   {Role: authz.RoleMaintenanceTech},
		"vendor": {Role: authz.RoleVendor},
		"gone":   {Role: authz.RoleClinician, DisabledAt: &at},
	}
	check := StaffFrom(func(_ context.Context, _, id string) (users.User, error) {
		u, ok := byID[id]
		if !ok {
			return users.User{}, errors.New("not found")
		}
		return u, nil
	})
	ctx := context.Background()
	if check(ctx, "t", "tech") != nil {
		t.Fatal("tech refused")
	}
	for _, id := range []string{"vendor", "gone", "missing"} {
		if check(ctx, "t", id) == nil {
			t.Errorf("%s accepted", id)
		}
	}
}

type fakeChecks struct{ guardian, level string }

func (f fakeChecks) ActsFor(_ context.Context, _, guardianID, _ string) error {
	if guardianID != f.guardian {
		return errors.New("SYNTH no")
	}
	return nil
}

func (f fakeChecks) Eligible(_ context.Context, _, _, levelRef string) error {
	if levelRef != f.level {
		return errors.New("SYNTH no")
	}
	return nil
}

// The hooks ask the module that publishes the checks; without one, a
// customer books only for themself and no level is eligible.
func TestHooksAskThePublishedChecks(t *testing.T) {
	ctx := context.Background()
	empty := &module.Context{}
	if actsFor(empty)(ctx, "t", "c1", "c1") != nil || actsFor(empty)(ctx, "t", "g", "c1") == nil || eligible(empty)(ctx, "t", "c1", "l") == nil {
		t.Fatal("without a source")
	}
	c := &module.Context{}
	src := fakeChecks{guardian: "g", level: "l"}
	if c.Provide(wireutil.ServiceActsFor, src) != nil || c.Provide(wireutil.ServiceLevelCheck, src) != nil {
		t.Fatal("provide")
	}
	if actsFor(c)(ctx, "t", "g", "c1") != nil || actsFor(c)(ctx, "t", "x", "c1") == nil {
		t.Fatal("acts for")
	}
	if eligible(c)(ctx, "t", "c1", "l") != nil || eligible(c)(ctx, "t", "c1", "other") == nil {
		t.Fatal("eligible")
	}
}
