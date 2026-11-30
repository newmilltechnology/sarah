package milpg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/mileage"
	milmigrations "newmill-platform/internal/modules/mileage/migrations"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// testPools returns the owner's pool, which migrates, and a pool that runs
// as newmill_app, so the test meets the app's grants and row security.
func testPools(ctx context.Context, t *testing.T) (owner, app *pgxpool.Pool) {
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
		t.Fatalf("ping test database: %v", err)
	}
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
	var ownerOK, appOK bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'),
		EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&ownerOK, &appOK); err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("parse test DSN")
	}
	cfg.ConnConfig.RuntimeParams["role"] = "newmill_app"
	app, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("app pool")
	}
	t.Cleanup(app.Close)
	return pool, app
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	owner, app := testPools(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, milmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				tenant, []string{"SYNTH-miles-a", "SYNTH-miles-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}
	dir := users.NewMemoryStore()
	mk := func(tenant string, r authz.Role, name string) authz.Actor {
		a := authz.Actor{TenantID: tenant, UserID: newID(t), Role: r, MFAVerified: true}
		if err := dir.Create(ctx, users.User{ID: a.UserID, TenantID: tenant, Email: name + "@example.invalid",
			DisplayName: "SYNTH " + name, Role: r, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	office, drv, officeB := mk(tenantA, authz.RoleAdmin, "office"), mk(tenantA, authz.RoleFrontDesk, "driver"), mk(tenantB, authz.RoleAdmin, "officeb")
	anchor := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	cfg := mileage.Config{Unit: mileage.UnitKm, Rate: 600, Commute: 40, Pay: mileage.Biweekly, Anchor: anchor, Loc: time.UTC}
	store := New(app, true)
	svc, err := mileage.New(mileage.Deps{Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()), FieldKey: bytes.Repeat([]byte{4}, 32),
		Driver: mileage.DefaultDriver, Staff: dir, Now: func() time.Time { return now },
		Config: func(context.Context, string) (mileage.Config, error) { return cfg, nil }})
	if err != nil {
		t.Fatal(err)
	}
	in := mileage.TripInput{Date: "2026-11-30", Tenths: 600, From: "SYNTH home", To: "SYNTH site", Purpose: mileage.Purposes[0]}
	a, err := svc.AddTrip(ctx, drv, in)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	now = now.Add(time.Minute)
	in.Tenths = 300
	b, err := svc.AddTrip(ctx, drv, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Tenths = 650
	if _, err := svc.UpdateTrip(ctx, drv, a.ID, 1, in); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := svc.UpdateTrip(ctx, drv, a.ID, 1, in); !errors.Is(err, mileage.ErrConflict) {
		t.Fatalf("stale: %v", err)
	}
	v, err := svc.MyPeriod(ctx, drv, "")
	if err != nil || len(v.Trips) != 2 || v.Trips[0].From != "SYNTH home" || v.Claims[0].Claim != 250 || v.Claims[1].Claim != 300 {
		t.Fatalf("period %v %+v", err, v)
	}
	if n, err := svc.MarkPaid(ctx, office, drv.UserID, "2026-11-18"); err != nil || n != 2 {
		t.Fatalf("paid %v %d", err, n)
	}
	if _, err := svc.VoidTrip(ctx, drv, b.ID, 2); !errors.Is(err, mileage.ErrConflict) {
		t.Fatalf("void paid: %v", err)
	}
	_, sum, err := svc.Summary(ctx, office, "2026-11-18")
	if err != nil || len(sum) != 1 || !sum[0].Paid || sum[0].Claim != 550 || sum[0].Amount != 33000 {
		t.Fatalf("summary %v %+v", err, sum)
	}
	if _, sumB, err := svc.Summary(ctx, officeB, "2026-11-18"); err != nil || len(sumB) != 0 {
		t.Fatalf("other business %v %+v", err, sumB)
	}
	var raw []byte
	if err := tenancy.WithTenant(ctx, owner, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT places_enc FROM mileage_trips WHERE id = $1`, a.ID).Scan(&raw)
	}); err != nil || bytes.Contains(raw, []byte("SYNTH")) {
		t.Fatalf("places not sealed: %v", err)
	}
	if err := tenancy.WithTenant(ctx, app, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM mileage_trips WHERE id = $1`, a.ID)
		return err
	}); err == nil {
		t.Fatal("app deleted a trip")
	}
}
