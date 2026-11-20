package pgcareteam

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/careteam"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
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

type fixture struct {
	pool                  *pgxpool.Pool
	tenantA, tenantB      string
	clinicianA, clinician string
	clinicianB            string
	client                string
}

func insertTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, id, name string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`, id, name)
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
}

func insertClinician(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, userID, email string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, false, true)`,
			userID, tenantID, email, "SYNTH Clinician", "SYNTH-not-a-real-password-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic clinician: %v", err)
	}
}

func setup(ctx context.Context, t *testing.T) fixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	fx := fixture{pool: pool, tenantA: newID(t), tenantB: newID(t), clinicianA: newID(t), clinician: newID(t),
		clinicianB: newID(t), client: newID(t)}
	insertTenant(ctx, t, pool, fx.tenantA, "SYNTH-careteam-tenant-a")
	insertTenant(ctx, t, pool, fx.tenantB, "SYNTH-careteam-tenant-b")
	insertClinician(ctx, t, pool, fx.tenantA, fx.clinicianA, "SYNTH-careteam-a@example.invalid")
	insertClinician(ctx, t, pool, fx.tenantA, fx.clinician, "SYNTH-careteam-a2@example.invalid")
	insertClinician(ctx, t, pool, fx.tenantB, fx.clinicianB, "SYNTH-careteam-b@example.invalid")
	return fx
}

func TestMigration0009UpAndDownOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	columns := func() map[string]string {
		rows, err := fx.pool.Query(ctx,
			`SELECT column_name, data_type FROM information_schema.columns WHERE table_name = 'care_team'`)
		if err != nil {
			t.Fatalf("read care_team columns: %v", err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var name, typ string
			if err := rows.Scan(&name, &typ); err != nil {
				t.Fatalf("scan column: %v", err)
			}
			out[name] = typ
		}
		return out
	}
	up := columns()
	if up["client_ref"] != "uuid" || up["id"] != "uuid" || up["started_at"] == "" || up["ended_at"] == "" {
		t.Fatalf("after 0009 up, care_team columns = %v", up)
	}
	// 0012 sits above 0009 and is rolled back first.
	for _, want := range []string{"0012", "0009"} {
		rolled, err := migrate.Down(ctx, fx.pool, migrations.FS)
		if err != nil || !rolled {
			t.Fatalf("migrate.Down = %v, %v; want %s rolled back", rolled, err, want)
		}
	}
	down := columns()
	if down["client_ref"] != "text" || down["id"] != "" || down["started_at"] != "" || down["ended_at"] != "" {
		t.Fatalf("after 0009 down, care_team columns = %v", down)
	}
	if err := migrate.Up(ctx, fx.pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up again: %v", err)
	}
}

func TestAddListEndAndAddAgainOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	s := New(fx.pool)
	at := time.Date(2026, 11, 17, 9, 0, 0, 123456000, time.UTC)

	m, err := s.Add(ctx, newMemberID(t), fx.tenantA, fx.clinicianA, fx.client, at, synthEvent(fx.tenantA, careteam.AuditAdd, at))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !ids.IsUUID(m.ID) || !m.StartedAt.Equal(at) {
		t.Fatalf("Add returned %+v", m)
	}
	if _, err := s.Add(ctx, newMemberID(t), fx.tenantA, fx.clinicianA, fx.client, at, synthEvent(fx.tenantA, careteam.AuditAdd, at)); !errors.Is(err, careteam.ErrAlreadyActive) {
		t.Fatalf("second active Add = %v; want ErrAlreadyActive", err)
	}
	list, err := s.ListActiveForClient(ctx, fx.tenantA, fx.client)
	if err != nil || len(list) != 1 || list[0].ID != m.ID || list[0].ClinicianID != fx.clinicianA {
		t.Fatalf("ListActiveForClient = %+v, %v; want the one membership", list, err)
	}
	if err := s.End(ctx, fx.tenantB, m.ID, at.Add(time.Hour), synthEvent(fx.tenantB, careteam.AuditEnd, at.Add(time.Hour))); !errors.Is(err, careteam.ErrNotFound) {
		t.Fatalf("End from another clinic = %v; want ErrNotFound", err)
	}
	if err := s.End(ctx, fx.tenantA, newID(t), at.Add(time.Hour), synthEvent(fx.tenantA, careteam.AuditEnd, at.Add(time.Hour))); !errors.Is(err, careteam.ErrNotFound) {
		t.Fatalf("End of an unknown id = %v; want ErrNotFound", err)
	}
	if err := s.End(ctx, fx.tenantA, m.ID, at.Add(-time.Hour), synthEvent(fx.tenantA, careteam.AuditEnd, at.Add(-time.Hour))); !errors.Is(err, careteam.ErrEndBeforeStart) {
		t.Fatalf("End before start = %v; want ErrEndBeforeStart", err)
	}
	if err := s.End(ctx, fx.tenantA, m.ID, at.Add(time.Hour), synthEvent(fx.tenantA, careteam.AuditEnd, at.Add(time.Hour))); err != nil {
		t.Fatalf("End: %v", err)
	}
	if err := s.End(ctx, fx.tenantA, m.ID, at.Add(2*time.Hour), synthEvent(fx.tenantA, careteam.AuditEnd, at.Add(2*time.Hour))); !errors.Is(err, careteam.ErrAlreadyEnded) {
		t.Fatalf("End twice = %v; want ErrAlreadyEnded", err)
	}
	if list, err := s.ListActiveForClient(ctx, fx.tenantA, fx.client); err != nil || len(list) != 0 {
		t.Fatalf("ListActiveForClient after End = %+v, %v; want none", list, err)
	}
	again, err := s.Add(ctx, newMemberID(t), fx.tenantA, fx.clinicianA, fx.client, at.Add(3*time.Hour), synthEvent(fx.tenantA, careteam.AuditAdd, at.Add(3*time.Hour)))
	if err != nil {
		t.Fatalf("Add again after End: %v", err)
	}
	if again.ID == m.ID {
		t.Error("Add again reused the ended membership's id")
	}
}
