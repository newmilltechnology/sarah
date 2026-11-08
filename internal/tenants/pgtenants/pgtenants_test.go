package pgtenants

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/tenants"
)

const validTenant = "1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"

var _ tenancy.Pool = (*fakePool)(nil)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgtenants test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

func TestInvalidIDsRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	upper := strings.ToUpper(validTenant)
	badIDs := []string{
		upper,
		validTenant[:len(validTenant)-1] + "G",
		"SYNTH-tenant-1",
		"",
		" ",
		strings.ToUpper(validTenant[:18]) + validTenant[18:],
		"1a1b1c1d2e2f4a3b8c4d5e5f6a7b8c9d",
		"1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9",
		"1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9de",
	}
	sets := []switches.Set{
		switches.Defaults(),
		{MFA: switches.Lower},
	}
	for i, id := range badIDs {
		set := sets[i%len(sets)]

		pool := &fakePool{}
		if _, err := New(pool).Get(ctx, id); !errors.Is(err, tenants.ErrInvalidID) {
			t.Errorf("Get(%q): error = %v; want %v", id, err, tenants.ErrInvalidID)
		}
		if pool.began != 0 {
			t.Errorf("Get(%q): opened a transaction (%d begins); want refusal before any query", id, pool.began)
		}

		pool = &fakePool{}
		if err := New(pool).SaveSwitches(ctx, id, set); !errors.Is(err, tenants.ErrInvalidID) {
			t.Errorf("SaveSwitches(%q): error = %v; want %v", id, err, tenants.ErrInvalidID)
		}
		if pool.began != 0 {
			t.Errorf("SaveSwitches(%q): opened a transaction (%d begins); want refusal before any query", id, pool.began)
		}
	}
}

func TestValidIDReachesThePool(t *testing.T) {
	ctx := context.Background()

	pool := &fakePool{}
	if _, err := New(pool).Get(ctx, validTenant); !errors.Is(err, errNoDatabase) {
		t.Errorf("Get: error = %v; want it to reach Begin and fail there", err)
	}
	if pool.began != 1 {
		t.Errorf("Get: made %d Begin calls; want exactly 1", pool.began)
	}

	pool = &fakePool{}
	if err := New(pool).SaveSwitches(ctx, validTenant, switches.Defaults()); !errors.Is(err, errNoDatabase) {
		t.Errorf("SaveSwitches: error = %v; want it to reach Begin and fail there", err)
	}
	if pool.began != 1 {
		t.Errorf("SaveSwitches: made %d Begin calls; want exactly 1", pool.began)
	}
}

func TestStoreSatisfiesTenantsStore(t *testing.T) {
	var store tenants.Store = New(&fakePool{})
	ctx := context.Background()
	if _, err := store.Get(ctx, "not-a-uuid"); !errors.Is(err, tenants.ErrInvalidID) {
		t.Errorf("Get with an invalid id = %v; want ErrInvalidID", err)
	}
	if err := store.SaveSwitches(ctx, "not-a-uuid", switches.Defaults()); !errors.Is(err, tenants.ErrInvalidID) {
		t.Errorf("SaveSwitches with an invalid id = %v; want ErrInvalidID", err)
	}
}
