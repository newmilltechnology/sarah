package catalogpg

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
	"newmill-platform/internal/modules/scheduling"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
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
	return newTestUUIDForFixture()
}

func newTestUUIDForFixture() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("test uuid generation failed")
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

func insertClinician(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, displayName string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, true)`,
			mustUUIDBytes(t, clinicianID), mustUUIDBytes(t, tenantID), displayName+"@example.invalid", displayName, "SYNTH-unusable-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic clinician: %v", err)
	}
}

func mergedSchedulingFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, schedmigrations.FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, scheduling FS): %v", err)
	}
	return merged
}

func mustUUIDBytes(t *testing.T, s string) [16]byte {
	t.Helper()
	b, ok := uuidBytes(s)
	if !ok {
		t.Fatalf("test uuid is not a uuid: %q", s)
	}
	return b
}

type seededCatalog struct {
	tenantA    string
	tenantB    string
	clinicianA string
	clinicianB string
}

func setupCatalogDB(ctx context.Context, t *testing.T) (*pgxpool.Pool, seededCatalog) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, mergedSchedulingFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	seed := seededCatalog{
		tenantA:    insertTenant(ctx, t, pool, "SYNTH-catalogpg-tenant-a"),
		tenantB:    insertTenant(ctx, t, pool, "SYNTH-catalogpg-tenant-b"),
		clinicianA: newTestUUID(t),
		clinicianB: newTestUUID(t),
	}
	insertClinician(ctx, t, pool, seed.tenantA, seed.clinicianA, "SYNTH-catalogpg-clinician-a")
	insertClinician(ctx, t, pool, seed.tenantB, seed.clinicianB, "SYNTH-catalogpg-clinician-b")
	return pool, seed
}

func synthScheduleFor(tenantID, clinicianID, timeZone string) scheduling.Schedule {
	return scheduling.Schedule{
		TenantID:    tenantID,
		ClinicianID: clinicianID,
		TimeZone:    timeZone,
	}
}

func synthTypeFor(tenantID, name string, minutes int) scheduling.AppointmentType {
	return scheduling.AppointmentType{
		ID:       newTestUUIDForFixture(),
		TenantID: tenantID,
		Name:     name,
		Length:   time.Duration(minutes) * time.Minute,
	}
}

func TestPutScheduleRoundTripsTimeZoneOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := store.PutSchedule(ctx, synthScheduleFor(seed.tenantA, seed.clinicianA, "America/New_York")); err != nil {
		t.Fatalf("PutSchedule: %v", err)
	}

	got, found, err := store.ScheduleFor(ctx, seed.tenantA, seed.clinicianA)
	if err != nil {
		t.Fatalf("ScheduleFor: %v", err)
	}
	if !found {
		t.Fatal("ScheduleFor did not find the written schedule")
	}
	if got.TimeZone != "America/New_York" {
		t.Errorf("TimeZone = %q; want America/New_York", got.TimeZone)
	}
	if got.TenantID != seed.tenantA {
		t.Errorf("TenantID = %q; want %q", got.TenantID, seed.tenantA)
	}
	if got.ClinicianID != seed.clinicianA {
		t.Errorf("ClinicianID = %q; want %q", got.ClinicianID, seed.clinicianA)
	}
	if _, ok := uuidBytes(got.ID); !ok {
		t.Errorf("ID = %q; want a canonical uuid generated by the database", got.ID)
	}
}

func TestPutScheduleChangesTimeZoneOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	first := synthScheduleFor(seed.tenantA, seed.clinicianA, "America/Chicago")
	if err := store.PutSchedule(ctx, first); err != nil {
		t.Fatalf("PutSchedule(first): %v", err)
	}
	second := synthScheduleFor(seed.tenantA, seed.clinicianA, "Europe/Dublin")
	if err := store.PutSchedule(ctx, second); err != nil {
		t.Fatalf("PutSchedule(second): %v", err)
	}

	got, found, err := store.ScheduleFor(ctx, seed.tenantA, seed.clinicianA)
	if err != nil {
		t.Fatalf("ScheduleFor: %v", err)
	}
	if !found {
		t.Fatal("ScheduleFor did not find the schedule after the second PutSchedule")
	}
	if got.TimeZone != "Europe/Dublin" {
		t.Errorf("TimeZone = %q; want Europe/Dublin", got.TimeZone)
	}

	// The count runs inside WithTenant: under forced row-level security a
	// query with no app.tenant_id set fails the policy's uuid cast (22P02).
	ids := map[string]bool{}
	err = tenancy.WithTenant(ctx, pool, seed.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id::text FROM schedules WHERE tenant_id = $1 AND clinician_id = $2`,
			mustUUIDBytes(t, seed.tenantA), mustUUIDBytes(t, seed.clinicianA))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids[id] = true
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("read schedules rows: %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("the tenant and clinician have %d schedule rows; want 1", len(ids))
	}
	if got.ID != "" && !ids[got.ID] {
		t.Errorf("ScheduleFor returned id %q; not among the %d rows", got.ID, len(ids))
	}
}

func TestScheduleForIsTenantScopedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := store.PutSchedule(ctx, synthScheduleFor(seed.tenantA, seed.clinicianA, "America/New_York")); err != nil {
		t.Fatalf("PutSchedule: %v", err)
	}

	got, found, err := store.ScheduleFor(ctx, seed.tenantB, seed.clinicianA)
	if err != nil {
		t.Fatalf("ScheduleFor under tenant B: %v", err)
	}
	if found {
		t.Fatal("the tenant A schedule was found under tenant B; row-level security did not scope it")
	}
	if got.ID != "" || got.TenantID != "" || got.ClinicianID != "" || got.TimeZone != "" {
		t.Errorf("ScheduleFor under tenant B returned a non-zero schedule: %+v", got)
	}

	if _, foundSelf, err := store.ScheduleFor(ctx, seed.tenantA, seed.clinicianB); err != nil {
		t.Fatalf("ScheduleFor for clinician B under tenant A: %v", err)
	} else if foundSelf {
		t.Error("ScheduleFor found a schedule for clinician B under tenant A; none was written")
	}
}

func TestAddAppointmentTypesRoundTripOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	visit := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-visit-60", 60)
	intake := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-intake-30", 30)
	if err := store.AddAppointmentType(ctx, visit); err != nil {
		t.Fatalf("AddAppointmentType(visit): %v", err)
	}
	if err := store.AddAppointmentType(ctx, intake); err != nil {
		t.Fatalf("AddAppointmentType(intake): %v", err)
	}

	types, err := store.AppointmentTypes(ctx, seed.tenantA)
	if err != nil {
		t.Fatalf("AppointmentTypes: %v", err)
	}
	if len(types) != 2 {
		t.Fatalf("AppointmentTypes returned %d types; want 2", len(types))
	}
	if types[0].Name != "SYNTH-catalogpg-intake-30" || types[0].Length != 30*time.Minute {
		t.Errorf("first type = %q %v; want SYNTH-catalogpg-intake-30 30m", types[0].Name, types[0].Length)
	}
	if types[1].Name != "SYNTH-catalogpg-visit-60" || types[1].Length != 60*time.Minute {
		t.Errorf("second type = %q %v; want SYNTH-catalogpg-visit-60 60m", types[1].Name, types[1].Length)
	}
	for i, typ := range types {
		if typ.ID == "" {
			t.Errorf("type %d has an empty id", i)
		}
		if typ.TenantID != seed.tenantA {
			t.Errorf("type %d TenantID = %q; want %q", i, typ.TenantID, seed.tenantA)
		}
	}
	if types[0].ID != intake.ID {
		t.Errorf("first type id = %q; want %q", types[0].ID, intake.ID)
	}
	if types[1].ID != visit.ID {
		t.Errorf("second type id = %q; want %q", types[1].ID, visit.ID)
	}
}

func TestAppointmentTypesSkipsRetiredOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	keep := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-keep", 20)
	retire := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-retire", 40)
	if err := store.AddAppointmentType(ctx, keep); err != nil {
		t.Fatalf("AddAppointmentType(keep): %v", err)
	}
	if err := store.AddAppointmentType(ctx, retire); err != nil {
		t.Fatalf("AddAppointmentType(retire): %v", err)
	}

	retiredAt := time.Date(2026, time.November, 3, 12, 0, 0, 0, time.UTC)
	err = tenancy.WithTenant(ctx, pool, seed.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE appointment_types SET retired_at = $1 WHERE id = $2`,
			retiredAt, mustUUIDBytes(t, retire.ID))
		return err
	})
	if err != nil {
		t.Fatalf("retire appointment type: %v", err)
	}

	types, err := store.AppointmentTypes(ctx, seed.tenantA)
	if err != nil {
		t.Fatalf("AppointmentTypes: %v", err)
	}
	if len(types) != 1 {
		t.Fatalf("AppointmentTypes returned %d types; want 1", len(types))
	}
	if types[0].ID != keep.ID || types[0].Name != "SYNTH-catalogpg-keep" {
		t.Errorf("AppointmentTypes returned %q (%s); want SYNTH-catalogpg-keep (%s)", types[0].Name, types[0].ID, keep.ID)
	}
}

func TestAddAppointmentTypeDuplicateNameIsErrDuplicateOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	first := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-followup", 30)
	if err := store.AddAppointmentType(ctx, first); err != nil {
		t.Fatalf("AddAppointmentType(first): %v", err)
	}

	second := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-followup", 45)
	if err := store.AddAppointmentType(ctx, second); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("AddAppointmentType(duplicate) error = %v; want ErrDuplicate", err)
	}

	types, err := store.AppointmentTypes(ctx, seed.tenantA)
	if err != nil {
		t.Fatalf("AppointmentTypes: %v", err)
	}
	if len(types) != 1 {
		t.Fatalf("AppointmentTypes returned %d types; want 1", len(types))
	}
	if types[0].ID != first.ID || types[0].Length != 30*time.Minute {
		t.Errorf("kept type = %q %v; want %q 30m", types[0].Name, types[0].Length, first.ID)
	}
}

func TestAppointmentTypesAreTenantScopedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := store.AddAppointmentType(ctx, synthTypeFor(seed.tenantA, "SYNTH-catalogpg-tenant-a-only", 15)); err != nil {
		t.Fatalf("AddAppointmentType: %v", err)
	}

	types, err := store.AppointmentTypes(ctx, seed.tenantB)
	if err != nil {
		t.Fatalf("AppointmentTypes under tenant B: %v", err)
	}
	if types == nil {
		t.Fatal("AppointmentTypes under tenant B returned nil; want an empty slice")
	}
	if len(types) != 0 {
		t.Fatalf("AppointmentTypes under tenant B returned %d types; want 0", len(types))
	}
}

func TestAppRoleCannotDeleteAppointmentTypesOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupCatalogDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	typ := synthTypeFor(seed.tenantA, "SYNTH-catalogpg-undeletable", 25)
	if err := store.AddAppointmentType(ctx, typ); err != nil {
		t.Fatalf("AddAppointmentType: %v", err)
	}

	err = tenancy.WithTenant(ctx, pool, seed.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM appointment_types`)
		return err
	})
	if err == nil {
		t.Fatal("DELETE FROM appointment_types as newmill_app succeeded; it must be refused")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("DELETE error = %v; want a PostgreSQL error", err)
	}
	if pgErr.Code != "42501" {
		t.Errorf("DELETE SQLSTATE = %s; want 42501 (insufficient_privilege)", pgErr.Code)
	}

	types, err := store.AppointmentTypes(ctx, seed.tenantA)
	if err != nil {
		t.Fatalf("AppointmentTypes after refused DELETE: %v", err)
	}
	if len(types) != 1 || types[0].ID != typ.ID {
		t.Fatalf("AppointmentTypes after refused DELETE returned %+v; want the one row %s", types, typ.ID)
	}
}
