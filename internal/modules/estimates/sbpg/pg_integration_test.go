package sbpg

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	"newmill-platform/internal/modules/estimates/sbsvc"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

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
		t.Fatalf("ping test database: %v", err)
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

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func inTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, sql string, args ...any) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		t.Fatalf("synthetic fixture insert: %v", err)
	}
}

func bill(t *testing.T, tenant, client, appt string) estimates.Superbill {
	at := time.Date(2027, 1, 5, 19, 0, 0, 0, time.UTC)
	day := func(d int) estapi.Date { return estapi.Date{Year: 2026, Month: time.December, Day: d} }
	return estimates.Superbill{
		ID: newID(t), TenantID: tenant, ClientRef: client, ClientName: "SYNTH Avery Quill",
		ClientDOB: estapi.Date{Year: 1990, Month: time.April, Day: 2}, ClientAddress: "1 SYNTH Lane, Synthtown HI 96813",
		PeriodFrom: day(1), PeriodTo: day(31), Diagnoses: []string{"F41.1"},
		Lines: []estimates.SuperbillLine{
			{AppointmentRef: appt, Label: "SYNTH Individual therapy", PaidCents: 17_000, Line: estapi.ServiceLine{
				DateOfService: day(8), Code: "90837", Modifiers: []string{"95"}, Units: 1, ChargeCents: 17_000,
				PlaceOfService: "10", DiagPointers: []int{1}, RenderingNPI: "1000000004"}},
			{Label: "SYNTH Intake", Line: estapi.ServiceLine{DateOfService: day(1), Code: "90791", Units: 1,
				ChargeCents: 20_000, PlaceOfService: "11", RenderingNPI: "1000000004"}},
		},
		IssuedAt: &at, DocSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Synthetic: true,
	}
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, estmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB, client := newID(t), newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		inTenant(ctx, t, pool, tenant, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenant, []string{"SYNTH-sb-a", "SYNTH-sb-b"}[i])
	}
	st := New(pool, true)
	page := []byte("<!doctype html><p>SYNTH superbill</p>")
	want := bill(t, tenantA, client, newID(t))
	ev := audit.Event{TenantID: tenantA, Action: sbsvc.ObjectSuperbill + sbsvc.ActIssue, ObjectType: sbsvc.ObjectSuperbill,
		ObjectID: want.ID, Outcome: sbsvc.OutcomeAllowed, Source: "test", At: *want.IssuedAt}
	if err := st.Save(ctx, want, page, []audit.Event{ev}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := st.Get(ctx, tenantA, want.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at not read")
	}
	got.CreatedAt = time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip differs:\n got %+v\nwant %+v", got, want)
	}
	if p, err := st.Page(ctx, tenantA, want.ID); err != nil || string(p) != string(page) {
		t.Fatalf("Page: %v", err)
	}
	if err := st.Save(ctx, want, page, nil); err == nil {
		t.Fatal("a superbill id was written twice")
	}
	if l, err := st.ListForClient(ctx, tenantA, client); err != nil || len(l) != 1 {
		t.Fatalf("ListForClient = %d, %v", len(l), err)
	}
	var pending int
	_ = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE delivered_at IS NULL`).Scan(&pending)
	})
	if pending != 1 {
		t.Fatalf("pending audit records = %d, want 1", pending)
	}
	if _, err := st.Get(ctx, tenantB, want.ID); !errors.Is(err, sbsvc.ErrNotFound) {
		t.Fatalf("other clinic Get: %v", err)
	}
	if _, err := st.Page(ctx, tenantB, want.ID); !errors.Is(err, sbsvc.ErrNotFound) {
		t.Fatalf("other clinic Page: %v", err)
	}
	if l, _ := st.ListForClient(ctx, tenantB, client); len(l) != 0 {
		t.Fatal("other clinic lists the superbill")
	}
}
