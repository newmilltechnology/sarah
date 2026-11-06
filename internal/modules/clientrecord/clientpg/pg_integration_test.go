package clientpg

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	clientmigrations "newmill-platform/internal/modules/clientrecord/migrations"
	"newmill-platform/internal/tenancy"
	coremigrations "newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

// advisoryLockKey is the same key internal/migrate's, internal/tenancy's and
// internal/audit/pgstore's integration tests take, so these packages do not
// reset the test schema under each other.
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
	if _, err := pool.Exec(ctx,
		`DROP TABLE IF EXISTS client_emergency_contacts, client_contact_prefs, clients CASCADE`); err != nil {
		t.Fatalf("drop client record tables: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`DROP TABLE IF EXISTS audit_log, sessions, care_team, users, tenants, schema_migrations CASCADE`); err != nil {
		t.Fatalf("drop core tables: %v", err)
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

func mergedClientFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, clientmigrations.FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, clientrecord FS): %v", err)
	}
	return merged
}

func setupClientDB(ctx context.Context, t *testing.T) (*pgxpool.Pool, string, string) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, mergedClientFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA := insertTenant(ctx, t, pool, "SYNTH-clientrecord-tenant-a")
	tenantB := insertTenant(ctx, t, pool, "SYNTH-clientrecord-tenant-b")
	return pool, tenantA, tenantB
}

func roundTripClient(tenantID, clientID string) clientrecord.Client {
	archived := time.Date(2026, time.November, 3, 12, 0, 0, 0, time.UTC)
	return clientrecord.Client{
		ID:            clientID,
		TenantID:      tenantID,
		LegalName:     "SYNTH-Alder Amara",
		PreferredName: "SYNTH-Amara",
		Pronouns:      "SYNTH-they",
		DateOfBirth:   time.Date(1980, time.March, 12, 0, 0, 0, 0, time.UTC),
		Phone:         "+1-555-555-0101",
		Email:         "SYNTH-amara@example.invalid",
		AddressLine1:  "1 SYNTH Beacon Street",
		AddressLine2:  "SYNTH-unit-2",
		City:          "SYNTH City",
		Region:        "SYNTH-region",
		PostalCode:    "SYNTH-postal",
		ContactPrefs: clientrecord.ContactPrefs{
			Channels:       []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS},
			AllowVoicemail: true,
		},
		EmergencyContact: clientrecord.EmergencyContact{
			Name:         "SYNTH-Elder Bede",
			Relationship: "SYNTH-relationship",
			Phone:        "+1-555-555-0202",
		},
		Status:     clientrecord.StatusArchived,
		CreatedAt:  time.Date(2026, time.November, 1, 9, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, time.November, 2, 10, 30, 0, 0, time.UTC),
		ArchivedAt: &archived,
		Synthetic:  true,
	}
}

func mustUUIDBytes(t *testing.T, s string) [16]byte {
	t.Helper()
	b, ok := uuidBytes(s)
	if !ok {
		t.Fatalf("test uuid is not a uuid: %q", s)
	}
	return b
}

func insertRawClient(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clientID string) {
	t.Helper()
	id := mustUUIDBytes(t, clientID)
	tenant := mustUUIDBytes(t, tenantID)
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO clients (id, tenant_id, legal_name, status, synthetic)
			 VALUES ($1, $2, $3, 'active', true)`,
			id, tenant, "SYNTH-NoPrefs")
		return err
	})
	if err != nil {
		t.Fatalf("insert raw client: %v", err)
	}
}

func insertEmergencyContact(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clientID, name, relationship, phone string, at time.Time) {
	t.Helper()
	id := mustUUIDBytes(t, clientID)
	tenant := mustUUIDBytes(t, tenantID)
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO client_emergency_contacts
			 (client_id, tenant_id, name, relationship, phone, synthetic, created_at)
			 VALUES ($1, $2, $3, $4, $5, true, $6)`,
			id, tenant, name, relationship, phone, at.UTC())
		return err
	})
	if err != nil {
		t.Fatalf("insert emergency contact: %v", err)
	}
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func TestGetRoundTripOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)
	want := roundTripClient(tenantA, clientID)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := store.Insert(ctx, want); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the inserted client")
	}

	if got.ID != want.ID {
		t.Errorf("ID = %q; want %q", got.ID, want.ID)
	}
	if got.TenantID != want.TenantID {
		t.Errorf("TenantID = %q; want %q", got.TenantID, want.TenantID)
	}
	if got.LegalName != want.LegalName {
		t.Errorf("LegalName = %q; want %q", got.LegalName, want.LegalName)
	}
	if got.PreferredName != want.PreferredName {
		t.Errorf("PreferredName = %q; want %q", got.PreferredName, want.PreferredName)
	}
	if got.Pronouns != want.Pronouns {
		t.Errorf("Pronouns = %q; want %q", got.Pronouns, want.Pronouns)
	}
	if got.DateOfBirth.Format("2006-01-02") != want.DateOfBirth.Format("2006-01-02") {
		t.Errorf("DateOfBirth = %s; want date %s", got.DateOfBirth.Format("2006-01-02"), want.DateOfBirth.Format("2006-01-02"))
	}
	if got.Phone != want.Phone {
		t.Errorf("Phone = %q; want %q", got.Phone, want.Phone)
	}
	if got.Email != want.Email {
		t.Errorf("Email = %q; want %q", got.Email, want.Email)
	}
	if got.AddressLine1 != want.AddressLine1 {
		t.Errorf("AddressLine1 = %q; want %q", got.AddressLine1, want.AddressLine1)
	}
	if got.AddressLine2 != want.AddressLine2 {
		t.Errorf("AddressLine2 = %q; want %q", got.AddressLine2, want.AddressLine2)
	}
	if got.City != want.City {
		t.Errorf("City = %q; want %q", got.City, want.City)
	}
	if got.Region != want.Region {
		t.Errorf("Region = %q; want %q", got.Region, want.Region)
	}
	if got.PostalCode != want.PostalCode {
		t.Errorf("PostalCode = %q; want %q", got.PostalCode, want.PostalCode)
	}
	if !slices.Equal(got.ContactPrefs.Channels, want.ContactPrefs.Channels) {
		t.Errorf("Channels = %v; want %v", got.ContactPrefs.Channels, want.ContactPrefs.Channels)
	}
	if got.ContactPrefs.AllowVoicemail != want.ContactPrefs.AllowVoicemail {
		t.Errorf("AllowVoicemail = %v; want %v", got.ContactPrefs.AllowVoicemail, want.ContactPrefs.AllowVoicemail)
	}
	if got.EmergencyContact != want.EmergencyContact {
		t.Errorf("EmergencyContact = %v; want %v", got.EmergencyContact, want.EmergencyContact)
	}
	if got.Status != want.Status {
		t.Errorf("Status = %q; want %q", got.Status, want.Status)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("CreatedAt = %v; want %v", got.CreatedAt, want.CreatedAt)
	}
	if !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("UpdatedAt = %v; want %v", got.UpdatedAt, want.UpdatedAt)
	}
	if !sameTimePtr(got.ArchivedAt, want.ArchivedAt) {
		t.Errorf("ArchivedAt = %v; want %v", got.ArchivedAt, want.ArchivedAt)
	}
	if got.Synthetic != want.Synthetic {
		t.Errorf("Synthetic = %v; want %v", got.Synthetic, want.Synthetic)
	}
}

func TestClientRowIsTenantScopedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, tenantB := setupClientDB(ctx, t)
	clientID := newTestUUID(t)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := store.Insert(ctx, roundTripClient(tenantA, clientID)); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	got, found, err := store.Get(ctx, tenantB, clientID)
	if err != nil {
		t.Fatalf("Get under tenant B: %v", err)
	}
	if found {
		t.Fatal("the tenant A client was found under tenant B; row-level security did not scope it")
	}
	if got.ID != "" || got.TenantID != "" || got.LegalName != "" {
		t.Error("Get under tenant B returned a non-zero client")
	}
}

func TestNoContactPrefsMeansNoChannelsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)
	insertRawClient(ctx, t, pool, tenantA, clientID)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the client without contact prefs")
	}
	if len(got.ContactPrefs.Channels) != 0 {
		t.Errorf("Channels = %v; want none when there is no prefs row", got.ContactPrefs.Channels)
	}
	if got.ContactPrefs.AllowVoicemail {
		t.Error("AllowVoicemail is true with no prefs row; want false")
	}
	if got.EmergencyContact != (clientrecord.EmergencyContact{}) {
		t.Errorf("EmergencyContact = %v; want empty with no contact row", got.EmergencyContact)
	}
}

func TestEarliestEmergencyContactOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)
	insertRawClient(ctx, t, pool, tenantA, clientID)

	earlier := time.Date(2026, time.January, 1, 9, 0, 0, 0, time.UTC)
	later := time.Date(2026, time.February, 1, 9, 0, 0, 0, time.UTC)
	insertEmergencyContact(ctx, t, pool, tenantA, clientID,
		"SYNTH-Earlier Contact", "SYNTH-relationship-earlier", "+1-555-555-0303", earlier)
	insertEmergencyContact(ctx, t, pool, tenantA, clientID,
		"SYNTH-Later Contact", "SYNTH-relationship-later", "+1-555-555-0304", later)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the client with two emergency contacts")
	}
	if got.EmergencyContact.Name != "SYNTH-Earlier Contact" {
		t.Errorf("EmergencyContact.Name = %q; want the earlier contact SYNTH-Earlier Contact", got.EmergencyContact.Name)
	}
	if got.EmergencyContact.Relationship != "SYNTH-relationship-earlier" {
		t.Errorf("EmergencyContact.Relationship = %q; want the earlier contact's relationship", got.EmergencyContact.Relationship)
	}
}

func TestAppRoleCannotDeleteClientsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := store.Insert(ctx, roundTripClient(tenantA, clientID)); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	err = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM clients`)
		return err
	})
	if err == nil {
		t.Fatal("DELETE FROM clients as newmill_app succeeded; it must be refused")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("DELETE error = %v; want a PostgreSQL error", err)
	}
	if pgErr.Code != "42501" {
		t.Errorf("DELETE SQLSTATE = %s; want 42501 (insufficient_privilege)", pgErr.Code)
	}

	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after refused DELETE: %v", err)
	}
	if !found {
		t.Fatal("the client row is gone after the refused DELETE")
	}
	if got.ID != clientID {
		t.Errorf("Get after refused DELETE returned ID %q; want %q", got.ID, clientID)
	}
}
