package schedpg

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

func insertAppointmentType(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, typeID, name string, lengthMinutes int) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO appointment_types (id, tenant_id, name, length_minutes, synthetic)
			 VALUES ($1, $2, $3, $4, true)`,
			mustUUIDBytes(t, typeID), mustUUIDBytes(t, tenantID), name, lengthMinutes)
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic appointment type: %v", err)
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

type seededScheduling struct {
	tenantA    string
	tenantB    string
	clinicianA string
	clinicianB string
	typeA      string
	typeB      string
}

func setupSchedDB(ctx context.Context, t *testing.T) (*pgxpool.Pool, seededScheduling) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, mergedSchedulingFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	seed := seededScheduling{
		tenantA:    insertTenant(ctx, t, pool, "SYNTH-schedpg-tenant-a"),
		tenantB:    insertTenant(ctx, t, pool, "SYNTH-schedpg-tenant-b"),
		clinicianA: newTestUUID(t),
		clinicianB: newTestUUID(t),
		typeA:      newTestUUID(t),
		typeB:      newTestUUID(t),
	}
	insertClinician(ctx, t, pool, seed.tenantA, seed.clinicianA, "SYNTH-schedpg-clinician-a")
	insertClinician(ctx, t, pool, seed.tenantB, seed.clinicianB, "SYNTH-schedpg-clinician-b")
	insertAppointmentType(ctx, t, pool, seed.tenantA, seed.typeA, "SYNTH-schedpg-visit-60", 60)
	insertAppointmentType(ctx, t, pool, seed.tenantB, seed.typeB, "SYNTH-schedpg-visit-30", 30)
	return pool, seed
}

func mustUUIDBytes(t *testing.T, s string) [16]byte {
	t.Helper()
	b, ok := uuidBytes(s)
	if !ok {
		t.Fatalf("test uuid is not a uuid: %q", s)
	}
	return b
}

func roundTripAppointment(tenantID, clinicianID, typeID string) scheduling.Appointment {
	start := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	return scheduling.Appointment{
		ID:          newTestUUIDForFixture(),
		TenantID:    tenantID,
		ClinicianID: clinicianID,
		ClientRef:   "22222222-2222-4222-8222-222222222222",
		TypeID:      typeID,
		RoomID:      "",
		SeriesID:    "",
		Start:       start,
		End:         start.Add(time.Hour),
		Status:      scheduling.Booked,
		Synthetic:   true,
		CreatedAt:   time.Date(2026, time.November, 1, 9, 0, 0, 0, time.UTC),
		UpdatedAt:   time.Date(2026, time.November, 2, 10, 30, 0, 0, time.UTC),
	}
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

func apptAt(tenantID, clinicianID, typeID string, start time.Time, length time.Duration) scheduling.Appointment {
	return scheduling.Appointment{
		ID:          newTestUUIDForFixture(),
		TenantID:    tenantID,
		ClinicianID: clinicianID,
		ClientRef:   "22222222-2222-4222-8222-222222222222",
		TypeID:      typeID,
		Start:       start,
		End:         start.Add(length),
		Status:      scheduling.Booked,
		Synthetic:   true,
		CreatedAt:   start.Add(-72 * time.Hour),
		UpdatedAt:   start.Add(-72 * time.Hour),
	}
}

func TestCreateGetRoundTripOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	want := roundTripAppointment(seed.tenantA, seed.clinicianA, seed.typeA)
	if err := store.Create(ctx, want); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, found, err := store.Get(ctx, seed.tenantA, want.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the created appointment")
	}

	if got.ID != want.ID {
		t.Errorf("ID = %q; want %q", got.ID, want.ID)
	}
	if got.TenantID != want.TenantID {
		t.Errorf("TenantID = %q; want %q", got.TenantID, want.TenantID)
	}
	if got.ClinicianID != want.ClinicianID {
		t.Errorf("ClinicianID = %q; want %q", got.ClinicianID, want.ClinicianID)
	}
	if got.ClientRef != want.ClientRef {
		t.Errorf("ClientRef = %q; want %q", got.ClientRef, want.ClientRef)
	}
	if got.TypeID != want.TypeID {
		t.Errorf("TypeID = %q; want %q", got.TypeID, want.TypeID)
	}
	if got.RoomID != "" {
		t.Errorf("RoomID = %q; want empty", got.RoomID)
	}
	if got.SeriesID != "" {
		t.Errorf("SeriesID = %q; want empty", got.SeriesID)
	}
	if !got.Start.Equal(want.Start) || got.Start.Location() != time.UTC {
		t.Errorf("Start = %v; want UTC %v", got.Start, want.Start)
	}
	if !got.End.Equal(want.End) || got.End.Location() != time.UTC {
		t.Errorf("End = %v; want UTC %v", got.End, want.End)
	}
	if got.Status != want.Status {
		t.Errorf("Status = %q; want %q", got.Status, want.Status)
	}
	if got.Synthetic != want.Synthetic {
		t.Errorf("Synthetic = %v; want %v", got.Synthetic, want.Synthetic)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) || got.CreatedAt.Location() != time.UTC {
		t.Errorf("CreatedAt = %v; want UTC %v", got.CreatedAt, want.CreatedAt)
	}
	if !got.UpdatedAt.Equal(want.UpdatedAt) || got.UpdatedAt.Location() != time.UTC {
		t.Errorf("UpdatedAt = %v; want UTC %v", got.UpdatedAt, want.UpdatedAt)
	}
}

func TestGetIsTenantScopedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := roundTripAppointment(seed.tenantA, seed.clinicianA, seed.typeA)
	if err := store.Create(ctx, appt); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, found, err := store.Get(ctx, seed.tenantB, appt.ID)
	if err != nil {
		t.Fatalf("Get under tenant B: %v", err)
	}
	if found {
		t.Fatal("the tenant A appointment was found under tenant B; row-level security did not scope it")
	}
	if got.ID != "" || got.TenantID != "" {
		t.Errorf("Get under tenant B returned a non-zero appointment: %+v", got)
	}
}

func TestListForClinicianOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	base := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	from := base
	to := base.Add(3 * time.Hour)

	a1 := apptAt(seed.tenantA, seed.clinicianA, seed.typeA, base, time.Hour)
	a2 := apptAt(seed.tenantA, seed.clinicianA, seed.typeA, base, time.Hour)
	a3 := apptAt(seed.tenantA, seed.clinicianA, seed.typeA, base.Add(90*time.Minute), time.Hour)
	aTouchingFrom := apptAt(seed.tenantA, seed.clinicianA, seed.typeA, base.Add(-time.Hour), time.Hour)
	aTouchingTo := apptAt(seed.tenantA, seed.clinicianA, seed.typeA, base.Add(3*time.Hour), time.Hour)
	b1 := apptAt(seed.tenantA, seed.clinicianB, seed.typeA, base.Add(30*time.Minute), time.Hour)

	for _, appt := range []scheduling.Appointment{a1, a2, a3, aTouchingFrom, aTouchingTo, b1} {
		if err := store.Create(ctx, appt); err != nil {
			t.Fatalf("Create %s: %v", appt.ID, err)
		}
	}

	list, err := store.ListForClinician(ctx, seed.tenantA, seed.clinicianA, from, to)
	if err != nil {
		t.Fatalf("ListForClinician clinician A: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("ListForClinician clinician A returned %d appointments; want 3", len(list))
	}
	wantClinicianIDs := map[string]bool{a1.ID: true, a2.ID: true, a3.ID: true}
	for i, appt := range list {
		if !wantClinicianIDs[appt.ID] {
			t.Errorf("ListForClinician clinician A includes unexpected appointment %q", appt.ID)
		}
		if appt.ClinicianID != seed.clinicianA {
			t.Errorf("ListForClinician clinician A item %d ClinicianID = %q; want %q", i, appt.ClinicianID, seed.clinicianA)
		}
		if i > 0 {
			prev := list[i-1]
			if appt.Start.Before(prev.Start) {
				t.Errorf("list order at %d: start %v after %v", i, appt.Start, prev.Start)
			}
			if appt.Start.Equal(prev.Start) && appt.ID < prev.ID {
				t.Errorf("list order at %d: id %q after %q with the same start", i, appt.ID, prev.ID)
			}
		}
	}
	if list[0].ID != a1.ID && list[0].ID != a2.ID {
		t.Errorf("first list item is %q; want one of the two appointments starting at %v", list[0].ID, base)
	}
	for _, excluded := range []string{aTouchingFrom.ID, aTouchingTo.ID, b1.ID} {
		for _, appt := range list {
			if appt.ID == excluded {
				t.Errorf("ListForClinician clinician A includes excluded appointment %q", excluded)
			}
		}
	}

	listAll, err := store.ListForClinician(ctx, seed.tenantA, "", from, to)
	if err != nil {
		t.Fatalf("ListForClinician every clinician: %v", err)
	}
	if len(listAll) != 4 {
		t.Fatalf("ListForClinician every clinician returned %d appointments; want 4", len(listAll))
	}
	included := map[string]bool{a1.ID: true, a2.ID: true, a3.ID: true, b1.ID: true}
	for i, appt := range listAll {
		if !included[appt.ID] {
			t.Errorf("ListForClinician every clinician includes unexpected appointment %q", appt.ID)
		}
		if i > 0 {
			prev := listAll[i-1]
			if appt.Start.Before(prev.Start) {
				t.Errorf("all-clinician order at %d: start %v after %v", i, appt.Start, prev.Start)
			}
			if appt.Start.Equal(prev.Start) && appt.ID < prev.ID {
				t.Errorf("all-clinician order at %d: id %q after %q with the same start", i, appt.ID, prev.ID)
			}
		}
	}
	sawB := false
	for _, appt := range listAll {
		if appt.ID == b1.ID {
			sawB = true
		}
	}
	if !sawB {
		t.Error("ListForClinician with an empty clinician id did not include clinician B's appointment")
	}
}

func TestUpdateOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	original := roundTripAppointment(seed.tenantA, seed.clinicianA, seed.typeA)
	if err := store.Create(ctx, original); err != nil {
		t.Fatalf("Create: %v", err)
	}

	updated := original
	updated.Status = scheduling.Confirmed
	updated.Start = original.Start.Add(3 * time.Hour)
	updated.End = updated.Start.Add(time.Hour)
	updated.UpdatedAt = time.Date(2026, time.November, 6, 13, 0, 0, 0, time.UTC)
	if err := store.Update(ctx, updated); err != nil {
		t.Fatalf("Update: %v", err)
	}

	got, found, err := store.Get(ctx, seed.tenantA, original.ID)
	if err != nil {
		t.Fatalf("Get after Update: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the updated appointment")
	}
	if got.Status != scheduling.Confirmed {
		t.Errorf("Status = %q; want confirmed", got.Status)
	}
	if !got.Start.Equal(updated.Start) || got.Start.Location() != time.UTC {
		t.Errorf("Start = %v; want UTC %v", got.Start, updated.Start)
	}
	if !got.End.Equal(updated.End) || got.End.Location() != time.UTC {
		t.Errorf("End = %v; want UTC %v", got.End, updated.End)
	}
	if !got.UpdatedAt.Equal(updated.UpdatedAt) || got.UpdatedAt.Location() != time.UTC {
		t.Errorf("UpdatedAt = %v; want UTC %v", got.UpdatedAt, updated.UpdatedAt)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("CreatedAt = %v; want unchanged %v", got.CreatedAt, original.CreatedAt)
	}
	if got.ID != original.ID || got.TenantID != original.TenantID {
		t.Errorf("ID/TenantID changed: %q/%q; want %q/%q", got.ID, got.TenantID, original.ID, original.TenantID)
	}
}

func TestUpdateMissingReturnsNotFoundOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	missing := roundTripAppointment(seed.tenantA, seed.clinicianA, seed.typeA)
	if err := store.Update(ctx, missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update(missing) error = %v; want ErrNotFound", err)
	}
}

func TestAppRoleCannotDeleteAppointmentsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, seed := setupSchedDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := roundTripAppointment(seed.tenantA, seed.clinicianA, seed.typeA)
	if err := store.Create(ctx, appt); err != nil {
		t.Fatalf("Create: %v", err)
	}

	err = tenancy.WithTenant(ctx, pool, seed.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM appointments`)
		return err
	})
	if err == nil {
		t.Fatal("DELETE FROM appointments as newmill_app succeeded; it must be refused")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("DELETE error = %v; want a PostgreSQL error", err)
	}
	if pgErr.Code != "42501" {
		t.Errorf("DELETE SQLSTATE = %s; want 42501 (insufficient_privilege)", pgErr.Code)
	}

	got, found, err := store.Get(ctx, seed.tenantA, appt.ID)
	if err != nil {
		t.Fatalf("Get after refused DELETE: %v", err)
	}
	if !found {
		t.Fatal("the appointment row is gone after the refused DELETE")
	}
	if got.ID != appt.ID {
		t.Errorf("Get after refused DELETE returned ID %q; want %q", got.ID, appt.ID)
	}
}
