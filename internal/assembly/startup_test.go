package assembly_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/all"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
	"newmill-platform/internal/serverwire"
)

// TestAssembliesWireAtStart: every assembly's modules wire as the server
// does at start (serverwire.Wire, then the jobs), with the product its
// build names. The pool never connects: the Data hooks only build services
// over it, so no database is needed, and a module that refuses a
// registration stops the test as it would stop the server.
func TestAssembliesWireAtStart(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://synth@127.0.0.1:1/synth?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	type startCase struct {
		name    string
		mods    []module.Module
		profile build.Profile
	}
	starts := []startCase{{"all (development)", all.Modules(), build.Clinic}}
	for _, a := range cases() {
		starts = append(starts, startCase{a.name, a.mods, a.profile})
	}
	for _, s := range starts {
		wired, err := serverwire.Wire(pool, key, nil, s.mods, map[string]string{"NEWMILL_BUILD": s.profile.Name()})
		if err != nil {
			t.Errorf("%s: the server would stop at start: %v", s.name, err)
			continue
		}
		deps := wired.Deps
		deps.Build = s.profile
		_ = wired.Jobs(deps)
		var _ server.Deps = deps
	}
}
