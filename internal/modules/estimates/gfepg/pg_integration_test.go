package gfepg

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
	"newmill-platform/internal/modules/estimates/gfesvc"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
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

func issued(t *testing.T, tenant, client, clinician, supersedes string) estimates.GFE {
	at := time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)
	due := estapi.Date{Year: 2026, Month: time.November, Day: 23}
	return estimates.GFE{
		ID: newID(t), TenantID: tenant, ClientRef: client, ClientName: "SYNTH Avery Quill",
		ClientDOB: estapi.Date{Year: 1990, Month: time.April, Day: 2}, PrimaryService: "SYNTH weekly therapy",
		Recurring: &estimates.RecurringScope{Every: "week", Count: 12, From: estapi.Date{Year: 2026, Month: time.December, Day: 1},
			To: estapi.Date{Year: 2027, Month: time.February, Day: 16}},
		Diagnoses: []string{"F41.1"},
		Lines: []estimates.GFELine{
			{RenderingClinicianID: clinician, Label: "SYNTH Individual therapy", Line: estapi.ServiceLine{
				DateOfService: estapi.Date{Year: 2026, Month: time.December, Day: 1}, Code: "90837", Modifiers: []string{"95"},
				Units: 1, ChargeCents: 17_000, PlaceOfService: "10", DiagPointers: []int{1}, RenderingNPI: "1000000004"}},
			{RenderingClinicianID: clinician, Label: "SYNTH Intake", Line: estapi.ServiceLine{
				DateOfService: estapi.Date{Year: 2026, Month: time.December, Day: 1}, Code: "90791",
				Units: 1, ChargeCents: 20_000, PlaceOfService: "11"}},
		},
		Status: estimates.Issued, DueBy: &due, IssuedAt: &at, Delivery: "electronic", SupersedesID: supersedes,
		DocSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Synthetic: true,
	}
}

func event(tenant, act, objectID string) audit.Event {
	return audit.Event{TenantID: tenant, Action: gfesvc.ObjectGFE + act, ObjectType: gfesvc.ObjectGFE, ObjectID: objectID,
		Outcome: gfesvc.OutcomeAllowed, Source: "test", At: time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)}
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
	tenantA, tenantB, clinician, client, client2 := newID(t), newID(t), newID(t), newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		inTenant(ctx, t, pool, tenant, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenant, []string{"SYNTH-gfe-a", "SYNTH-gfe-b"}[i])
	}
	inTenant(ctx, t, pool, tenantA,
		`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
		 VALUES ($1, $2, 'SYNTH-gfe@example.invalid', 'SYNTH Clinician', 'clinician', 'SYNTH-not-a-real-password-hash', false, true)`,
		clinician, tenantA)

	st := New(pool, true)
	page := []byte("<!doctype html><p>SYNTH estimate</p>")
	first := issued(t, tenantA, client, clinician, "")
	if err := st.SaveIssued(ctx, first, page, []audit.Event{event(tenantA, gfesvc.ActIssue, first.ID)}); err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	got, err := st.Get(ctx, tenantA, first.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatal("timestamps not read")
	}
	got.CreatedAt, got.UpdatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, first) {
		t.Fatalf("round trip differs:\n got %+v\nwant %+v", got, first)
	}
	if p, err := st.Page(ctx, tenantA, first.ID); err != nil || string(p) != string(page) {
		t.Fatalf("Page: %v", err)
	}

	second := issued(t, tenantA, client, clinician, first.ID)
	second.Recurring, second.Diagnoses, second.DueBy = nil, nil, nil
	second.Lines = second.Lines[1:]
	evs := []audit.Event{event(tenantA, gfesvc.ActIssue, second.ID), event(tenantA, gfesvc.ActSupersede, first.ID)}
	if err := st.SaveIssued(ctx, second, page, evs); err != nil {
		t.Fatalf("supersede: %v", err)
	}
	old, _ := st.Get(ctx, tenantA, first.ID)
	if old.Status != estimates.Superseded {
		t.Fatalf("old status %s", old.Status)
	}
	third := issued(t, tenantA, client, clinician, first.ID)
	if err := st.SaveIssued(ctx, third, page, nil); !errors.Is(err, gfesvc.ErrNotSupersedable) {
		t.Fatalf("supersede a superseded estimate: %v", err)
	}
	other := issued(t, tenantA, client2, clinician, second.ID)
	if err := st.SaveIssued(ctx, other, page, nil); !errors.Is(err, gfesvc.ErrNotSupersedable) {
		t.Fatalf("supersede another client's estimate: %v", err)
	}
	if _, err := st.Get(ctx, tenantA, third.ID); !errors.Is(err, gfesvc.ErrNotFound) {
		t.Fatalf("a refused estimate was saved: %v", err)
	}
	list, err := st.ListForClient(ctx, tenantA, client)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListForClient = %d, %v", len(list), err)
	}

	var pending int
	_ = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE delivered_at IS NULL`).Scan(&pending)
	})
	if pending != 3 {
		t.Fatalf("pending audit records = %d, want 3", pending)
	}

	// The other clinic sees nothing.
	if _, err := st.Get(ctx, tenantB, first.ID); !errors.Is(err, gfesvc.ErrNotFound) {
		t.Fatalf("other clinic Get: %v", err)
	}
	if l, err := st.ListForClient(ctx, tenantB, client); err != nil || len(l) != 0 {
		t.Fatalf("other clinic list: %d, %v", len(l), err)
	}
	if _, err := st.Page(ctx, tenantB, first.ID); !errors.Is(err, gfesvc.ErrNotFound) {
		t.Fatalf("other clinic Page: %v", err)
	}
}
