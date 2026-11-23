package paywire

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/payments"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	"newmill-platform/internal/modules/payments/paypg"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

const synthTenant = "5c5c5c5c-0000-4000-8000-000000000001"

var synthAt = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

func paySettings(t *testing.T) *settings.Settings {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(payments.Settings()...); err != nil {
		t.Fatal(err)
	}
	return &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
}

func TestNewNeedsPoolAndSettings(t *testing.T) {
	if _, err := New(nil, paySettings(t)); err == nil {
		t.Error("New with no pool: no error")
	}
}

func TestConfigReadsSettings(t *testing.T) {
	ctx := context.Background()
	s := paySettings(t)
	if got, err := (Config{Settings: s}).Config(ctx, synthTenant); err != nil || got != payments.DefaultConfig() {
		t.Fatalf("unset = %+v, %v", got, err)
	}
	if err := s.Set(ctx, synthTenant, payments.KeyEnabled, "true", "", synthAt); err != nil {
		t.Fatal(err)
	}
	if got, err := (Config{Settings: s}).Config(ctx, synthTenant); err != nil || !got.Enabled {
		t.Fatalf("enabled = %+v, %v", got, err)
	}
}

func TestNoPrices(t *testing.T) {
	if m, ok, err := (NoPrices{}).BookingPrice(context.Background(), synthTenant, synthTenant); ok || err != nil || m.Cents != 0 {
		t.Errorf("BookingPrice = %v, %v, %v; want no price", m, ok, err)
	}
}

// TestWiredLive builds the service as the server does, over a pool acting as
// newmill_app, and posts an invoice's charge twice with the same id: it is
// stored once, and audited through the core's chain.
func TestWiredLive(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	owner, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(owner.Close)
	lock, err := owner.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire lock connection: %v", err)
	}
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		lock.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		lock.Release()
	})
	var ok bool
	if err := owner.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&ok); err != nil || !ok {
		t.Skip("role newmill_app is missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, owner); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), owner) })
	fsys, err := migrate.Merge(coremigrations.FS, paymigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, fsys); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenant, lease := newID(t), newID(t)
	if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, 'SYNTH-paywire', '{}'::jsonb, true)`, tenant); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE newmill_app`)
		return err
	}
	app, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(app.Close)

	s := paySettings(t)
	if err := s.Set(ctx, tenant, payments.KeyEnabled, "true", "", synthAt); err != nil {
		t.Fatal(err)
	}
	svc, err := New(app, s)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fee := payments.Charge{ID: newID(t), TenantID: tenant, AccountRef: lease, Kind: payments.Fee,
		Amount: payments.Dollars(2500), Synthetic: true, CreatedAt: synthAt}
	if c, ok, err := svc.PostCharge(ctx, fee); err != nil || !ok || c.ID != fee.ID {
		t.Fatalf("PostCharge = %+v, %v, %v", c, ok, err)
	}
	if _, ok, err := svc.PostCharge(ctx, fee); ok || err != nil {
		t.Errorf("retry = %v, %v; want nothing added", ok, err)
	}
	store, err := paypg.New(app)
	if err != nil {
		t.Fatal(err)
	}
	cs, _, err := store.ListForAccount(ctx, tenant, lease)
	if err != nil || len(cs) != 1 || cs[0].ID != fee.ID {
		t.Fatalf("stored = %+v, %v; want the one fee", cs, err)
	}
	var n int
	if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE tenant_id = $1::uuid AND action = 'payment.charge_create'`, tenant).Scan(&n)
	}); err != nil || n != 2 {
		t.Errorf("audit rows = %d, %v; want 2 (one per try)", n, err)
	}
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
