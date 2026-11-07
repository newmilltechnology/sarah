package availpg

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/scheduling/availability"
	schedulingmigrations "newmill-platform/internal/modules/scheduling/migrations"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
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

func dropAll(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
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

func mustUUIDBytes(t *testing.T, s string) [16]byte {
	t.Helper()
	b, ok := uuidBytes(s)
	if !ok {
		t.Fatalf("test uuid is not a canonical uuid: %q", s)
	}
	return b
}

func mergedSchedulingFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, schedulingmigrations.FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, scheduling FS): %v", err)
	}
	return merged
}

type seededAvailability struct {
	tenantA    string
	tenantB    string
	clinicianA string
	clinicianB string
}

func insertTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	id := newTestUUID(t)
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
		id, name); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
	return id
}

func insertClinician(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, name string) {
	t.Helper()
	tenant := mustUUIDBytes(t, tenantID)
	clinician := mustUUIDBytes(t, clinicianID)
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, true)`,
			clinician, tenant, name+"@example.invalid", name, "SYNTH-unusable-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic clinician: %v", err)
	}
}

func seedAvailability(ctx context.Context, t *testing.T, pool *pgxpool.Pool) seededAvailability {
	t.Helper()
	ids := seededAvailability{
		tenantA:    insertTenant(ctx, t, pool, "SYNTH-availability-tenant-a"),
		tenantB:    insertTenant(ctx, t, pool, "SYNTH-availability-tenant-b"),
		clinicianA: newTestUUID(t),
		clinicianB: newTestUUID(t),
	}
	insertClinician(ctx, t, pool, ids.tenantA, ids.clinicianA, "SYNTH-availability-clinician-a")
	insertClinician(ctx, t, pool, ids.tenantB, ids.clinicianB, "SYNTH-availability-clinician-b")
	return ids
}

func setupAvailabilityDB(ctx context.Context, t *testing.T) (*pgxpool.Pool, seededAvailability) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, mergedSchedulingFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	return pool, seedAvailability(ctx, t, pool)
}

func TestAddRuleThenRulesRoundTripOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	toAdd := []availability.WeeklyRule{
		{Weekday: time.Sunday, Start: "10:00", End: "11:00"},
		{Weekday: time.Tuesday, Start: "09:00", End: "17:00"},
		{Weekday: time.Monday, Start: "13:00", End: "17:00"},
		{Weekday: time.Monday, Start: "09:00", End: "12:00"},
	}
	for i, rule := range toAdd {
		if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA, rule); err != nil {
			t.Fatalf("AddRule %d: %v", i, err)
		}
	}

	got, err := store.Rules(ctx, ids.tenantA, ids.clinicianA)
	if err != nil {
		t.Fatalf("Rules: %v", err)
	}
	want := []availability.WeeklyRule{
		{Weekday: time.Sunday, Start: "10:00", End: "11:00"},
		{Weekday: time.Monday, Start: "09:00", End: "12:00"},
		{Weekday: time.Monday, Start: "13:00", End: "17:00"},
		{Weekday: time.Tuesday, Start: "09:00", End: "17:00"},
	}
	if len(got) != len(want) {
		t.Fatalf("Rules returned %d rules; want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Weekday != want[i].Weekday {
			t.Errorf("rule %d Weekday = %d; want %d", i, got[i].Weekday, want[i].Weekday)
		}
		if got[i].Start != want[i].Start {
			t.Errorf("rule %d Start = %q; want %q", i, got[i].Start, want[i].Start)
		}
		if got[i].End != want[i].End {
			t.Errorf("rule %d End = %q; want %q", i, got[i].End, want[i].End)
		}
	}
}

func TestRetiredRuleIsNotReturnedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	active := availability.WeeklyRule{Weekday: time.Tuesday, Start: "09:00", End: "17:00"}
	retired := availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "12:00"}
	if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA, active); err != nil {
		t.Fatalf("AddRule active: %v", err)
	}
	if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA, retired); err != nil {
		t.Fatalf("AddRule retired: %v", err)
	}

	retiredAt := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	err = tenancy.WithTenant(ctx, pool, ids.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE availability_rules SET retired_at = $1 WHERE clinician_id = $2 AND weekday = $3`,
			retiredAt, mustUUIDBytes(t, ids.clinicianA), int(retired.Weekday))
		return err
	})
	if err != nil {
		t.Fatalf("retire rule directly: %v", err)
	}

	got, err := store.Rules(ctx, ids.tenantA, ids.clinicianA)
	if err != nil {
		t.Fatalf("Rules: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Rules returned %d rules; want only the active one", len(got))
	}
	if got[0].Weekday != active.Weekday || got[0].Start != active.Start || got[0].End != active.End {
		t.Errorf("Rules = %v; want the active Tuesday 09:00-17:00 rule", got[0])
	}
}

func TestExceptionsOverlapOrderAndKindsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	offStart := time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC)
	offEnd := time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC)
	extraStart := time.Date(2026, time.November, 2, 10, 30, 0, 0, time.UTC)
	extraEnd := time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC)
	cancelStart := time.Date(2026, time.November, 2, 10, 15, 0, 0, time.UTC)
	cancelEnd := time.Date(2026, time.November, 2, 10, 45, 0, 0, time.UTC)

	exceptions := []availability.Exception{
		{Start: offStart, End: offEnd, Kind: availability.Off},
		{Start: extraStart, End: extraEnd, Kind: availability.Extra},
		{Start: cancelStart, End: cancelEnd, Kind: availability.Off},
		{Start: time.Date(2026, time.November, 2, 9, 30, 0, 0, time.UTC), End: offStart, Kind: availability.Extra},
		{Start: offEnd, End: time.Date(2026, time.November, 2, 11, 30, 0, 0, time.UTC), Kind: availability.Off},
		{Start: time.Date(2026, time.November, 2, 8, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 9, 0, 0, 0, time.UTC), Kind: availability.Extra},
	}
	for i, exception := range exceptions {
		if err := store.AddException(ctx, ids.tenantA, ids.clinicianA, exception); err != nil {
			t.Fatalf("AddException %d: %v", i, err)
		}
	}

	cancelledAt := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	err = tenancy.WithTenant(ctx, pool, ids.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE availability_exceptions SET cancelled_at = $1
			 WHERE clinician_id = $2 AND kind = 'off' AND starts_at = $3`,
			cancelledAt, mustUUIDBytes(t, ids.clinicianA), cancelStart)
		return err
	})
	if err != nil {
		t.Fatalf("cancel exception directly: %v", err)
	}

	from := time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC)
	got, err := store.Exceptions(ctx, ids.tenantA, ids.clinicianA, from, to)
	if err != nil {
		t.Fatalf("Exceptions: %v", err)
	}

	want := []availability.Exception{
		{Start: offStart, End: offEnd, Kind: availability.Off},
		{Start: extraStart, End: extraEnd, Kind: availability.Extra},
	}
	if len(got) != len(want) {
		t.Fatalf("Exceptions returned %d exceptions; want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("exception %d = %s/%s; want %s/%s", i,
				got[i].Start.Format(time.RFC3339), got[i].End.Format(time.RFC3339),
				want[i].Start.Format(time.RFC3339), want[i].End.Format(time.RFC3339))
		}
		if got[i].Kind != want[i].Kind {
			t.Errorf("exception %d Kind = %v; want %v", i, got[i].Kind, want[i].Kind)
		}
		if got[i].Start.Location() != time.UTC || got[i].End.Location() != time.UTC {
			t.Errorf("exception %d times are not in UTC", i)
		}
	}
}

func TestAvailabilityIsTenantScopedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA,
		availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "17:00"}); err != nil {
		t.Fatalf("AddRule tenant A: %v", err)
	}
	if err := store.AddException(ctx, ids.tenantA, ids.clinicianA,
		availability.Exception{
			Start: time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC),
			End:   time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC),
			Kind:  availability.Off,
		}); err != nil {
		t.Fatalf("AddException tenant A: %v", err)
	}

	rulesB, err := store.Rules(ctx, ids.tenantB, ids.clinicianA)
	if err != nil {
		t.Fatalf("Rules tenant B: %v", err)
	}
	if len(rulesB) != 0 {
		t.Errorf("tenant B sees %d tenant A rules; want none", len(rulesB))
	}
	exceptionsB, err := store.Exceptions(ctx, ids.tenantB, ids.clinicianA,
		time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.November, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Exceptions tenant B: %v", err)
	}
	if len(exceptionsB) != 0 {
		t.Errorf("tenant B sees %d tenant A exceptions; want none", len(exceptionsB))
	}
}

func TestOpenOverRulesAndExceptionsReadBackOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rules := []availability.WeeklyRule{
		{Weekday: time.Sunday, Start: "10:00", End: "11:00"},
		{Weekday: time.Monday, Start: "09:00", End: "12:00"},
		{Weekday: time.Monday, Start: "13:00", End: "17:00"},
		{Weekday: time.Tuesday, Start: "10:00", End: "12:00"},
	}
	for i, rule := range rules {
		if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA, rule); err != nil {
			t.Fatalf("AddRule %d: %v", i, err)
		}
	}

	exceptions := []availability.Exception{
		{Start: time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC), Kind: availability.Off},
		{Start: time.Date(2026, time.November, 2, 15, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 16, 30, 0, 0, time.UTC), Kind: availability.Off},
		{Start: time.Date(2026, time.November, 2, 14, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 15, 0, 0, 0, time.UTC), Kind: availability.Extra},
		{Start: time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 13, 0, 0, 0, time.UTC), Kind: availability.Off},
		{Start: time.Date(2026, time.November, 3, 11, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 3, 13, 0, 0, 0, time.UTC), Kind: availability.Extra},
		{Start: time.Date(2026, time.November, 4, 9, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 4, 11, 0, 0, 0, time.UTC), Kind: availability.Extra},
		{Start: time.Date(2026, time.November, 8, 10, 30, 0, 0, time.UTC), End: time.Date(2026, time.November, 8, 11, 0, 0, 0, time.UTC), Kind: availability.Off},
	}
	for i, exception := range exceptions {
		if err := store.AddException(ctx, ids.tenantA, ids.clinicianA, exception); err != nil {
			t.Fatalf("AddException %d: %v", i, err)
		}
	}

	from := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)
	readRules, err := store.Rules(ctx, ids.tenantA, ids.clinicianA)
	if err != nil {
		t.Fatalf("Rules: %v", err)
	}
	readExceptions, err := store.Exceptions(ctx, ids.tenantA, ids.clinicianA, from, to)
	if err != nil {
		t.Fatalf("Exceptions: %v", err)
	}

	got, err := availability.Open(time.UTC, readRules, readExceptions, from, to)
	if err != nil {
		t.Fatalf("availability.Open: %v", err)
	}
	want := []availability.Interval{
		{Start: time.Date(2026, time.November, 2, 9, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 2, 13, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 15, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 2, 16, 30, 0, 0, time.UTC), End: time.Date(2026, time.November, 2, 17, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 3, 13, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 4, 9, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 4, 11, 0, 0, 0, time.UTC)},
		{Start: time.Date(2026, time.November, 8, 10, 0, 0, 0, time.UTC), End: time.Date(2026, time.November, 8, 10, 30, 0, 0, time.UTC)},
	}
	if len(got) != len(want) {
		t.Fatalf("Open returned %d intervals; want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("interval %d = %s/%s; want %s/%s", i,
				got[i].Start.Format(time.RFC3339), got[i].End.Format(time.RFC3339),
				want[i].Start.Format(time.RFC3339), want[i].End.Format(time.RFC3339))
		}
		if got[i].Start.Location() != time.UTC || got[i].End.Location() != time.UTC {
			t.Errorf("interval %d times are not in UTC", i)
		}
	}
}

func TestAppRoleCannotDeleteAvailabilityRulesOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, ids := setupAvailabilityDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := store.AddRule(ctx, ids.tenantA, ids.clinicianA,
		availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "17:00"}); err != nil {
		t.Fatalf("AddRule: %v", err)
	}

	err = tenancy.WithTenant(ctx, pool, ids.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM availability_rules`)
		return err
	})
	if err == nil {
		t.Fatal("DELETE FROM availability_rules as newmill_app succeeded; it must be refused")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("DELETE error = %v; want a PostgreSQL error", err)
	}
	if pgErr.Code != "42501" {
		t.Errorf("DELETE SQLSTATE = %s; want 42501 (insufficient_privilege)", pgErr.Code)
	}

	got, err := store.Rules(ctx, ids.tenantA, ids.clinicianA)
	if err != nil {
		t.Fatalf("Rules after refused DELETE: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Rules after refused DELETE returned %d rules; want 1", len(got))
	}
}
