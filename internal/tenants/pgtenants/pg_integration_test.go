package pgtenants

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/tenants"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

type testFixture struct {
	pool        *pgxpool.Pool
	tenantA     string
	tenantB     string
	unknownID   string
	badSwitches string
}

func testPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatal("ping test database failed")
	}
	return pool
}

func lockTestDB(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection for test lock: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
}

func requireRoles(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ownerOK, appOK bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`,
	).Scan(&ownerOK, &appOK)
	if err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
}

func newTestUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hexDigits[v>>4], hexDigits[v&0x0f])
	}
	return string(out)
}

func insertSyntheticTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, name string, covered bool, rawSwitches string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic)
			 VALUES ($1, $2, $3, $4::jsonb, true)`,
			tenantID, name, covered, rawSwitches)
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
}

func setupTenantsDB(ctx context.Context, t *testing.T) testFixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)

	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() {
		if err := testdb.Reset(context.WithoutCancel(ctx), pool); err != nil {
			t.Errorf("reset test database: %v", err)
		}
	})

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	fx := testFixture{pool: pool}
	fx.tenantA = newTestUUID(t)
	fx.tenantB = newTestUUID(t)
	fx.unknownID = newTestUUID(t)
	fx.badSwitches = newTestUUID(t)
	insertSyntheticTenant(ctx, t, pool, fx.tenantA, "SYNTH-tenant-a", true, `{"mfa":"full","retention":"lower"}`)
	insertSyntheticTenant(ctx, t, pool, fx.tenantB, "SYNTH-tenant-b", false, `{}`)
	insertSyntheticTenant(ctx, t, pool, fx.badSwitches, "SYNTH-tenant-bad-switches", true, `[]`)
	return fx
}

func TestGetSyntheticTenantOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupTenantsDB(ctx, t)
	store := New(fx.pool)

	got, err := store.Get(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != fx.tenantA {
		t.Errorf("Get ID = %q; want %q", got.ID, fx.tenantA)
	}
	if !got.HIPAACovered {
		t.Errorf("Get HIPAACovered = false; want true")
	}
	if got.Switches.MFA != switches.Full {
		t.Errorf("Get MFA = %v; want full", got.Switches.MFA)
	}
	if got.Switches.Retention != switches.Lower {
		t.Errorf("Get Retention = %v; want lower", got.Switches.Retention)
	}
	if got.Switches.IdleLogoff != switches.Full {
		t.Errorf("Get IdleLogoff = %v; want full", got.Switches.IdleLogoff)
	}

	other, err := store.Get(ctx, fx.tenantB)
	if err != nil {
		t.Fatalf("Get tenant B: %v", err)
	}
	if other.HIPAACovered {
		t.Errorf("Get tenant B HIPAACovered = true; want false")
	}
	if other.Switches != switches.Defaults() {
		t.Errorf("Get tenant B switches = %+v; want all full", other.Switches)
	}
}

func TestSaveSwitchesRoundTripOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupTenantsDB(ctx, t)
	store := New(fx.pool)

	want := switches.Set{AuditReads: switches.Lower, NotificationContent: switches.Lower}
	if err := store.SaveSwitches(ctx, fx.tenantA, want); err != nil {
		t.Fatalf("SaveSwitches: %v", err)
	}

	got, err := store.Get(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Get after SaveSwitches: %v", err)
	}
	if got.Switches != want {
		t.Errorf("round trip switches = %+v; want %+v", got.Switches, want)
	}
	if !got.HIPAACovered {
		t.Errorf("SaveSwitches moved HIPAACovered to false; want it left true")
	}

	// Saving one clinic's switches leaves the other clinic alone.
	other, err := store.Get(ctx, fx.tenantB)
	if err != nil {
		t.Fatalf("Get tenant B after SaveSwitches on tenant A: %v", err)
	}
	if other.Switches != switches.Defaults() {
		t.Errorf("tenant B switches = %+v; want all full", other.Switches)
	}
}

func TestUnknownTenantIDOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupTenantsDB(ctx, t)
	store := New(fx.pool)

	if _, err := store.Get(ctx, fx.unknownID); !errors.Is(err, tenants.ErrNotFound) {
		t.Errorf("Get unknown id = %v; want ErrNotFound", err)
	}
	if err := store.SaveSwitches(ctx, fx.unknownID, switches.Defaults()); !errors.Is(err, tenants.ErrNotFound) {
		t.Errorf("SaveSwitches unknown id = %v; want ErrNotFound", err)
	}
}

func TestNonObjectSwitchesIsAnErrorOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupTenantsDB(ctx, t)
	store := New(fx.pool)

	got, err := store.Get(ctx, fx.badSwitches)
	if err == nil {
		t.Fatalf("Get on a row whose switches is not an object = %+v; want an error, not defaults", got)
	}
	if errors.Is(err, tenants.ErrNotFound) {
		t.Fatalf("Get on a row whose switches is not an object = ErrNotFound; want a decode error")
	}
}
