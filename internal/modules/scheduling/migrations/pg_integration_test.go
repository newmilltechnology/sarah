package migrations

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

var _ migrate.Pool = (*pgxpool.Pool)(nil)

var schedulingTables = []string{
	"schedules",
	"appointment_types",
	"availability_rules",
	"availability_exceptions",
	"appointments",
}

const advisoryLockKey = "newmill-platform integration tests"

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
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, advisoryLockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, advisoryLockKey)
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

func dropAll(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS
		appointments, availability_exceptions, availability_rules, appointment_types, schedules,
		audit_log, sessions, care_team, users, tenants, schema_migrations CASCADE`); err != nil {
		t.Fatalf("drop test tables: %v", err)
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
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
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

func tableNames(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tables []string) map[string]bool {
	t.Helper()
	rows, err := pool.Query(ctx,
		`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1)`, tables)
	if err != nil {
		t.Fatalf("query tables: %v", err)
	}
	defer rows.Close()
	found := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		found[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	return found
}

type seededScheduling struct {
	tenantA    string
	tenantB    string
	clinicianA string
	clinicianB string
	typeA      string
	typeB      string
}

func seedTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, typeID, clinicianName, typeName string, lengthMinutes int, startsAt, endsAt time.Time) error {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
		 VALUES ($1, $2, $3, $4, 'clinician', $5, true)`,
		clinicianID, tenantID, clinicianName+"@example.invalid", clinicianName, "SYNTH-unusable-hash"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO appointment_types (id, tenant_id, name, length_minutes, synthetic)
		 VALUES ($1, $2, $3, $4, true)`,
		typeID, tenantID, typeName, lengthMinutes); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO appointments (id, tenant_id, clinician_id, client_ref, type_id, starts_at, ends_at, status, synthetic)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, 'booked', true)`,
		newTestUUID(t), tenantID, clinicianID, newTestUUID(t), typeID, startsAt, endsAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func seedScheduling(ctx context.Context, t *testing.T, pool *pgxpool.Pool) seededScheduling {
	t.Helper()
	tenantA := newTestUUID(t)
	tenantB := newTestUUID(t)
	for _, row := range []struct {
		id   string
		name string
	}{
		{tenantA, "SYNTH-scheduling-tenant-a"},
		{tenantB, "SYNTH-scheduling-tenant-b"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			row.id, row.name); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}

	ids := seededScheduling{
		tenantA:    tenantA,
		tenantB:    tenantB,
		clinicianA: newTestUUID(t),
		clinicianB: newTestUUID(t),
		typeA:      newTestUUID(t),
		typeB:      newTestUUID(t),
	}

	if err := seedTenant(ctx, t, pool, ids.tenantA, ids.clinicianA, ids.typeA,
		"SYNTH-scheduling-clinician-a", "SYNTH-scheduling-visit-15", 15,
		time.Date(2026, time.September, 1, 9, 0, 0, 0, time.UTC),
		time.Date(2026, time.September, 1, 9, 15, 0, 0, time.UTC)); err != nil {
		t.Fatalf("seed tenant A: %v", err)
	}
	if err := seedTenant(ctx, t, pool, ids.tenantB, ids.clinicianB, ids.typeB,
		"SYNTH-scheduling-clinician-b", "SYNTH-scheduling-visit-30", 30,
		time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC),
		time.Date(2026, time.September, 1, 10, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("seed tenant B: %v", err)
	}
	return ids
}

func mergedSchedulingFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, scheduling FS): %v", err)
	}
	return merged
}

func TestSchedulingMigrationsUpDownCleanly(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	merged := mergedSchedulingFS(t)
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("migrate.FromFS(merged FS): %v", err)
	}

	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	var applied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if applied != len(migs) {
		t.Fatalf("schema_migrations has %d rows, want %d", applied, len(migs))
	}

	present := tableNames(ctx, t, pool, schedulingTables)
	for _, table := range schedulingTables {
		if !present[table] {
			t.Errorf("table %s was not created by Up", table)
		}
	}

	rolledBack := 0
	for {
		ok, err := migrate.Down(ctx, pool, merged)
		if err != nil {
			t.Fatalf("migrate.Down: %v", err)
		}
		if !ok {
			break
		}
		rolledBack++
	}
	if rolledBack != len(migs) {
		t.Errorf("rolled back %d migrations, want %d", rolledBack, len(migs))
	}

	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&remaining); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if remaining != 0 {
		t.Errorf("schema_migrations has %d rows after rolling back everything, want 0", remaining)
	}
	left := tableNames(ctx, t, pool, schedulingTables)
	if len(left) != 0 {
		t.Errorf("scheduling tables %v still exist after rolling back everything, want none", left)
	}
}

func TestSchedulingTenantIsolationAndNoDelete(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	merged := mergedSchedulingFS(t)
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	ids := seedScheduling(ctx, t, pool)

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	t.Cleanup(conn.Release)
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`)
	})

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, ids.tenantA); err != nil {
		t.Fatalf("set app.tenant_id: %v", err)
	}

	var seen int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM appointments`).Scan(&seen); err != nil {
		t.Fatalf("select from appointments as newmill_app: %v", err)
	}
	if seen != 1 {
		t.Errorf("newmill_app under tenant A sees %d appointments with no tenant filter, want 1 (tenant B's is hidden)", seen)
	}

	var seenB int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM appointments WHERE tenant_id = $1`, ids.tenantB).Scan(&seenB); err != nil {
		t.Fatalf("select tenant B appointments as newmill_app: %v", err)
	}
	if seenB != 0 {
		t.Errorf("newmill_app under tenant A sees %d tenant B appointments, want 0", seenB)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM appointments`); err == nil {
		t.Error("newmill_app was able to DELETE from appointments")
	} else {
		wantInsufficientPrivilege(t, err, "DELETE")
	}
}

func TestSchedulingAppointmentConstraintsRefused(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	merged := mergedSchedulingFS(t)
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	ids := seedScheduling(ctx, t, pool)

	invalid := []struct {
		label  string
		starts time.Time
		ends   time.Time
		status string
	}{
		{
			label:  "ends_at not after starts_at",
			starts: time.Date(2026, time.September, 1, 9, 0, 0, 0, time.UTC),
			ends:   time.Date(2026, time.September, 1, 9, 0, 0, 0, time.UTC),
			status: "booked",
		},
		{
			label:  "appointment longer than 8 hours",
			starts: time.Date(2026, time.September, 1, 9, 0, 0, 0, time.UTC),
			ends:   time.Date(2026, time.September, 1, 18, 0, 0, 0, time.UTC),
			status: "booked",
		},
		{
			label:  "unknown status",
			starts: time.Date(2026, time.September, 1, 9, 0, 0, 0, time.UTC),
			ends:   time.Date(2026, time.September, 1, 9, 30, 0, 0, time.UTC),
			status: "unknown",
		},
	}

	for _, row := range invalid {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin transaction: %v", err)
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, ids.tenantA); err != nil {
			tx.Rollback(ctx)
			t.Fatalf("set app.tenant_id: %v", err)
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO appointments (id, tenant_id, clinician_id, client_ref, type_id, starts_at, ends_at, status, synthetic)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true)`,
			newTestUUID(t), ids.tenantA, ids.clinicianA, newTestUUID(t), ids.typeA,
			row.starts, row.ends, row.status)
		if err == nil {
			t.Errorf("%s: database accepted the invalid appointment", row.label)
		} else {
			wantCheckViolation(t, err, row.label)
		}
		tx.Rollback(ctx)
	}
}

func wantInsufficientPrivilege(t *testing.T, err error, operation string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Errorf("%s on appointments: got %v, want a PostgreSQL error", operation, err)
		return
	}
	if pgErr.Code != "42501" {
		t.Errorf("%s on appointments: got SQLSTATE %s, want 42501 (insufficient_privilege)", operation, pgErr.Code)
	}
}

func wantCheckViolation(t *testing.T, err error, label string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Errorf("%s: got %v, want a PostgreSQL check violation", label, err)
		return
	}
	if pgErr.Code != "23514" {
		t.Errorf("%s: got SQLSTATE %s, want 23514 (check_violation)", label, pgErr.Code)
	}
}
