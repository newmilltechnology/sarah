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
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

// testdb.LockKey is the shared key internal/migrate's, internal/tenancy's,
// internal/testdb's and internal/audit/pgstore's integration tests take, so
// these packages do not reset the test schema under each other.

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

func TestListOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, tenantB := setupClientDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	idsA := []string{newTestUUID(t), newTestUUID(t), newTestUUID(t)}
	namesA := []string{"SYNTH-Zed", "SYNTH-Alder", "SYNTH-Alder"}
	for i := range idsA {
		c := roundTripClient(tenantA, idsA[i])
		c.LegalName = namesA[i]
		if err := store.Insert(ctx, c); err != nil {
			t.Fatalf("Insert tenant A client %d: %v", i, err)
		}
	}

	clientB := newTestUUID(t)
	cB := roundTripClient(tenantB, clientB)
	cB.LegalName = "SYNTH-Bravo"
	if err := store.Insert(ctx, cB); err != nil {
		t.Fatalf("Insert tenant B client: %v", err)
	}

	list, err := store.List(ctx, tenantA)
	if err != nil {
		t.Fatalf("List tenant A: %v", err)
	}
	if len(list) != len(idsA) {
		t.Fatalf("List tenant A returned %d clients; want %d", len(list), len(idsA))
	}
	for i, c := range list {
		if c.TenantID != tenantA {
			t.Errorf("List item %d TenantID = %q; want tenant A", i, c.TenantID)
		}
		if c.ID == clientB {
			t.Errorf("List tenant A includes tenant B client %q", clientB)
		}
		if i > 0 {
			prev := list[i-1]
			if c.LegalName < prev.LegalName {
				t.Errorf("List order at %d: legal_name %q after %q", i, c.LegalName, prev.LegalName)
			}
			if c.LegalName == prev.LegalName && c.ID < prev.ID {
				t.Errorf("List order at %d: id %q after %q with the same legal_name", i, c.ID, prev.ID)
			}
		}

		got, found, err := store.Get(ctx, tenantA, c.ID)
		if err != nil {
			t.Fatalf("Get listed client %s: %v", c.ID, err)
		}
		if !found {
			t.Fatalf("Get did not find listed client %s", c.ID)
		}
		if !slices.Equal(c.ContactPrefs.Channels, got.ContactPrefs.Channels) {
			t.Errorf("List prefs channels for %s = %v; Get says %v", c.ID, c.ContactPrefs.Channels, got.ContactPrefs.Channels)
		}
		if c.ContactPrefs.AllowVoicemail != got.ContactPrefs.AllowVoicemail {
			t.Errorf("List AllowVoicemail for %s = %v; Get says %v", c.ID, c.ContactPrefs.AllowVoicemail, got.ContactPrefs.AllowVoicemail)
		}
		if c.EmergencyContact != got.EmergencyContact {
			t.Errorf("List emergency contact for %s = %v; Get says %v", c.ID, c.EmergencyContact, got.EmergencyContact)
		}
	}

	tenantC := insertTenant(ctx, t, pool, "SYNTH-clientrecord-tenant-c")
	empty, err := store.List(ctx, tenantC)
	if err != nil {
		t.Fatalf("List empty tenant: %v", err)
	}
	if empty == nil {
		t.Fatal("List of an empty tenant returned nil; want an empty slice")
	}
	if len(empty) != 0 {
		t.Fatalf("List of an empty tenant returned %d clients; want 0", len(empty))
	}
}

func TestUpdateDetailsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	clientID := newTestUUID(t)
	original := roundTripClient(tenantA, clientID)
	original.Status = clientrecord.StatusActive
	original.ArchivedAt = nil
	if err := store.Insert(ctx, original); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	updated := original
	updated.LegalName = "SYNTH-Alder Updated"
	updated.PreferredName = "SYNTH-Amara Updated"
	updated.Pronouns = ""
	updated.DateOfBirth = time.Date(1990, time.June, 4, 0, 0, 0, 0, time.UTC)
	updated.Phone = "+1-555-555-0199"
	updated.Email = "SYNTH-updated@example.invalid"
	updated.AddressLine1 = "2 SYNTH Beacon Street"
	updated.AddressLine2 = ""
	updated.City = "SYNTH Other City"
	updated.Region = ""
	updated.PostalCode = "SYNTH-other-postal"
	updated.ContactPrefs = clientrecord.ContactPrefs{
		Channels:       []clientapi.Channel{clientapi.ChannelSMS},
		AllowVoicemail: false,
	}
	updated.EmergencyContact = clientrecord.EmergencyContact{
		Name:         "SYNTH-New Contact",
		Relationship: "",
		Phone:        "+1-555-555-0299",
	}
	updated.UpdatedAt = time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)

	ok, err := store.UpdateDetails(ctx, updated)
	if err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}
	if !ok {
		t.Fatal("UpdateDetails reported false for an existing client")
	}

	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after UpdateDetails: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the updated client")
	}
	if got.LegalName != updated.LegalName {
		t.Errorf("LegalName = %q; want %q", got.LegalName, updated.LegalName)
	}
	if got.PreferredName != updated.PreferredName {
		t.Errorf("PreferredName = %q; want %q", got.PreferredName, updated.PreferredName)
	}
	if got.Pronouns != updated.Pronouns {
		t.Errorf("Pronouns = %q; want %q", got.Pronouns, updated.Pronouns)
	}
	if !got.DateOfBirth.Equal(updated.DateOfBirth) {
		t.Errorf("DateOfBirth = %v; want %v", got.DateOfBirth, updated.DateOfBirth)
	}
	if got.Phone != updated.Phone {
		t.Errorf("Phone = %q; want %q", got.Phone, updated.Phone)
	}
	if got.Email != updated.Email {
		t.Errorf("Email = %q; want %q", got.Email, updated.Email)
	}
	if got.AddressLine1 != updated.AddressLine1 {
		t.Errorf("AddressLine1 = %q; want %q", got.AddressLine1, updated.AddressLine1)
	}
	if got.AddressLine2 != updated.AddressLine2 {
		t.Errorf("AddressLine2 = %q; want %q", got.AddressLine2, updated.AddressLine2)
	}
	if got.City != updated.City {
		t.Errorf("City = %q; want %q", got.City, updated.City)
	}
	if got.Region != updated.Region {
		t.Errorf("Region = %q; want %q", got.Region, updated.Region)
	}
	if got.PostalCode != updated.PostalCode {
		t.Errorf("PostalCode = %q; want %q", got.PostalCode, updated.PostalCode)
	}
	if !slices.Equal(got.ContactPrefs.Channels, updated.ContactPrefs.Channels) {
		t.Errorf("Channels = %v; want %v", got.ContactPrefs.Channels, updated.ContactPrefs.Channels)
	}
	if got.ContactPrefs.AllowVoicemail != updated.ContactPrefs.AllowVoicemail {
		t.Errorf("AllowVoicemail = %v; want %v", got.ContactPrefs.AllowVoicemail, updated.ContactPrefs.AllowVoicemail)
	}
	if got.EmergencyContact != updated.EmergencyContact {
		t.Errorf("EmergencyContact = %v; want %v", got.EmergencyContact, updated.EmergencyContact)
	}
	if !got.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Errorf("UpdatedAt = %v; want %v", got.UpdatedAt, updated.UpdatedAt)
	}

	if got.ID != original.ID {
		t.Errorf("ID changed to %q; want %q", got.ID, original.ID)
	}
	if got.TenantID != original.TenantID {
		t.Errorf("TenantID changed to %q; want %q", got.TenantID, original.TenantID)
	}
	if got.Status != original.Status {
		t.Errorf("Status changed to %q; want %q", got.Status, original.Status)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("CreatedAt changed to %v; want %v", got.CreatedAt, original.CreatedAt)
	}
	if !sameTimePtr(got.ArchivedAt, original.ArchivedAt) {
		t.Errorf("ArchivedAt changed to %v; want %v", got.ArchivedAt, original.ArchivedAt)
	}
	if got.Synthetic != original.Synthetic {
		t.Errorf("Synthetic changed to %v; want %v", got.Synthetic, original.Synthetic)
	}
}

func TestUpdateDetailsRefusesArchivedClientOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	clientID := newTestUUID(t)
	original := roundTripClient(tenantA, clientID)
	original.Status = clientrecord.StatusActive
	original.ArchivedAt = nil
	if err := store.Insert(ctx, original); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	archivedAt := time.Date(2026, time.November, 6, 8, 0, 0, 0, time.UTC)
	ok, err := store.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusActive, clientrecord.StatusArchived, archivedAt)
	if err != nil {
		t.Fatalf("SetStatus active->archived: %v", err)
	}
	if !ok {
		t.Fatal("SetStatus active->archived reported false")
	}

	before, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after archive: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the archived client")
	}
	if before.Status != clientrecord.StatusArchived {
		t.Errorf("Status = %q; want archived", before.Status)
	}
	if !sameTimePtr(before.ArchivedAt, &archivedAt) {
		t.Errorf("ArchivedAt = %v; want %v", before.ArchivedAt, archivedAt)
	}
	if !before.UpdatedAt.Equal(archivedAt) {
		t.Errorf("UpdatedAt = %v; want %v", before.UpdatedAt, archivedAt)
	}

	attempt := before
	attempt.LegalName = "SYNTH-Alder Changed After Archive"
	attempt.PreferredName = "SYNTH-Amara Changed"
	attempt.Pronouns = "SYNTH-they Changed"
	attempt.DateOfBirth = time.Date(1990, time.June, 4, 0, 0, 0, 0, time.UTC)
	attempt.Phone = "+1-555-555-0199"
	attempt.Email = "SYNTH-changed@example.invalid"
	attempt.AddressLine1 = "2 SYNTH Beacon Street"
	attempt.AddressLine2 = ""
	attempt.City = "SYNTH Other City"
	attempt.Region = ""
	attempt.PostalCode = "SYNTH-other-postal"
	attempt.ContactPrefs = clientrecord.ContactPrefs{
		Channels:       []clientapi.Channel{clientapi.ChannelSMS},
		AllowVoicemail: false,
	}
	attempt.EmergencyContact = clientrecord.EmergencyContact{
		Name:         "SYNTH-New Contact",
		Relationship: "",
		Phone:        "+1-555-555-0299",
	}
	attempt.UpdatedAt = time.Date(2026, time.November, 6, 9, 0, 0, 0, time.UTC)

	ok, err = store.UpdateDetails(ctx, attempt)
	if err != nil {
		t.Fatalf("UpdateDetails on archived client: %v", err)
	}
	if ok {
		t.Fatal("UpdateDetails reported true for an archived client")
	}

	after, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after refused update: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the client after the refused update")
	}
	if after.ID != before.ID {
		t.Errorf("ID = %q; want unchanged %q", after.ID, before.ID)
	}
	if after.TenantID != before.TenantID {
		t.Errorf("TenantID = %q; want unchanged %q", after.TenantID, before.TenantID)
	}
	if after.LegalName != before.LegalName {
		t.Errorf("LegalName = %q; want unchanged %q", after.LegalName, before.LegalName)
	}
	if after.PreferredName != before.PreferredName {
		t.Errorf("PreferredName = %q; want unchanged %q", after.PreferredName, before.PreferredName)
	}
	if after.Pronouns != before.Pronouns {
		t.Errorf("Pronouns = %q; want unchanged %q", after.Pronouns, before.Pronouns)
	}
	if !after.DateOfBirth.Equal(before.DateOfBirth) {
		t.Errorf("DateOfBirth = %v; want unchanged %v", after.DateOfBirth, before.DateOfBirth)
	}
	if after.Phone != before.Phone {
		t.Errorf("Phone = %q; want unchanged %q", after.Phone, before.Phone)
	}
	if after.Email != before.Email {
		t.Errorf("Email = %q; want unchanged %q", after.Email, before.Email)
	}
	if after.AddressLine1 != before.AddressLine1 {
		t.Errorf("AddressLine1 = %q; want unchanged %q", after.AddressLine1, before.AddressLine1)
	}
	if after.AddressLine2 != before.AddressLine2 {
		t.Errorf("AddressLine2 = %q; want unchanged %q", after.AddressLine2, before.AddressLine2)
	}
	if after.City != before.City {
		t.Errorf("City = %q; want unchanged %q", after.City, before.City)
	}
	if after.Region != before.Region {
		t.Errorf("Region = %q; want unchanged %q", after.Region, before.Region)
	}
	if after.PostalCode != before.PostalCode {
		t.Errorf("PostalCode = %q; want unchanged %q", after.PostalCode, before.PostalCode)
	}
	if !slices.Equal(after.ContactPrefs.Channels, before.ContactPrefs.Channels) {
		t.Errorf("Channels = %v; want unchanged %v", after.ContactPrefs.Channels, before.ContactPrefs.Channels)
	}
	if after.ContactPrefs.AllowVoicemail != before.ContactPrefs.AllowVoicemail {
		t.Errorf("AllowVoicemail = %v; want unchanged %v", after.ContactPrefs.AllowVoicemail, before.ContactPrefs.AllowVoicemail)
	}
	if after.EmergencyContact != before.EmergencyContact {
		t.Errorf("EmergencyContact = %v; want unchanged %v", after.EmergencyContact, before.EmergencyContact)
	}
	if after.Status != before.Status {
		t.Errorf("Status = %q; want unchanged %q", after.Status, before.Status)
	}
	if !sameTimePtr(after.ArchivedAt, before.ArchivedAt) {
		t.Errorf("ArchivedAt = %v; want unchanged %v", after.ArchivedAt, before.ArchivedAt)
	}
	if !after.CreatedAt.Equal(before.CreatedAt) {
		t.Errorf("CreatedAt = %v; want unchanged %v", after.CreatedAt, before.CreatedAt)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("UpdatedAt = %v; want unchanged %v", after.UpdatedAt, before.UpdatedAt)
	}
	if after.Synthetic != before.Synthetic {
		t.Errorf("Synthetic = %v; want unchanged %v", after.Synthetic, before.Synthetic)
	}
}

func TestUpdateDetailsCrossTenantOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, tenantB := setupClientDB(ctx, t)
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	clientBID := newTestUUID(t)
	original := roundTripClient(tenantB, clientBID)
	if err := store.Insert(ctx, original); err != nil {
		t.Fatalf("Insert tenant B client: %v", err)
	}

	c := original
	c.TenantID = tenantA
	c.LegalName = "SYNTH-CrossTenantUpdate"
	c.UpdatedAt = time.Date(2026, time.November, 5, 15, 0, 0, 0, time.UTC)
	ok, err := store.UpdateDetails(ctx, c)
	if err != nil {
		t.Fatalf("UpdateDetails under tenant A: %v", err)
	}
	if ok {
		t.Fatal("UpdateDetails under tenant A changed the tenant B client")
	}

	got, found, err := store.Get(ctx, tenantB, clientBID)
	if err != nil {
		t.Fatalf("Get tenant B client after refused update: %v", err)
	}
	if !found {
		t.Fatal("tenant B client disappeared after the refused update")
	}
	if got.LegalName != original.LegalName {
		t.Errorf("LegalName = %q; want unchanged %q", got.LegalName, original.LegalName)
	}
	if !got.UpdatedAt.Equal(original.UpdatedAt) {
		t.Errorf("UpdatedAt = %v; want unchanged %v", got.UpdatedAt, original.UpdatedAt)
	}
	if !slices.Equal(got.ContactPrefs.Channels, original.ContactPrefs.Channels) {
		t.Errorf("Channels = %v; want unchanged %v", got.ContactPrefs.Channels, original.ContactPrefs.Channels)
	}
	if got.EmergencyContact != original.EmergencyContact {
		t.Errorf("EmergencyContact = %v; want unchanged %v", got.EmergencyContact, original.EmergencyContact)
	}
}

func TestUpdateDetailsInsertsPrefsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)
	insertRawClient(ctx, t, pool, tenantA, clientID)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c := clientrecord.Client{
		ID:        clientID,
		TenantID:  tenantA,
		LegalName: "SYNTH-NoPrefs",
		ContactPrefs: clientrecord.ContactPrefs{
			Channels:       []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS},
			AllowVoicemail: true,
		},
		UpdatedAt: time.Date(2026, time.November, 5, 16, 0, 0, 0, time.UTC),
		Synthetic: true,
	}
	ok, err := store.UpdateDetails(ctx, c)
	if err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}
	if !ok {
		t.Fatal("UpdateDetails reported false for the client without prefs")
	}

	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after UpdateDetails: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the client after UpdateDetails")
	}
	if !slices.Equal(got.ContactPrefs.Channels, c.ContactPrefs.Channels) {
		t.Errorf("Channels = %v; want %v", got.ContactPrefs.Channels, c.ContactPrefs.Channels)
	}
	if got.ContactPrefs.AllowVoicemail != c.ContactPrefs.AllowVoicemail {
		t.Errorf("AllowVoicemail = %v; want %v", got.ContactPrefs.AllowVoicemail, c.ContactPrefs.AllowVoicemail)
	}
	if got.EmergencyContact != (clientrecord.EmergencyContact{}) {
		t.Errorf("EmergencyContact = %v; want empty because no contact was set", got.EmergencyContact)
	}

	var synthetic bool
	err = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT synthetic FROM client_contact_prefs WHERE client_id = $1`, mustUUIDBytes(t, clientID),
		).Scan(&synthetic)
	})
	if err != nil {
		t.Fatalf("read inserted prefs synthetic flag: %v", err)
	}
	if !synthetic {
		t.Error("inserted contact prefs row does not carry synthetic true")
	}
}

func TestSetStatusOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)
	clientID := newTestUUID(t)
	insertRawClient(ctx, t, pool, tenantA, clientID)

	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	archivedAt := time.Date(2026, time.November, 6, 9, 0, 0, 0, time.UTC)
	ok, err := store.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusActive, clientrecord.StatusArchived, archivedAt)
	if err != nil {
		t.Fatalf("SetStatus active->archived: %v", err)
	}
	if !ok {
		t.Fatal("SetStatus active->archived reported false")
	}
	got, found, err := store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after archive: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the archived client")
	}
	if got.Status != clientrecord.StatusArchived {
		t.Errorf("Status = %q; want archived", got.Status)
	}
	if !sameTimePtr(got.ArchivedAt, &archivedAt) {
		t.Errorf("ArchivedAt = %v; want %v", got.ArchivedAt, archivedAt)
	}
	if !got.UpdatedAt.Equal(archivedAt) {
		t.Errorf("UpdatedAt = %v; want %v", got.UpdatedAt, archivedAt)
	}

	reactivatedAt := time.Date(2026, time.November, 6, 10, 0, 0, 0, time.UTC)
	ok, err = store.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusArchived, clientrecord.StatusActive, reactivatedAt)
	if err != nil {
		t.Fatalf("SetStatus archived->active: %v", err)
	}
	if !ok {
		t.Fatal("SetStatus archived->active reported false")
	}
	got, found, err = store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after reactivation: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the reactivated client")
	}
	if got.Status != clientrecord.StatusActive {
		t.Errorf("Status = %q; want active", got.Status)
	}
	if got.ArchivedAt != nil {
		t.Errorf("ArchivedAt = %v; want nil after reactivation", got.ArchivedAt)
	}
	if !got.UpdatedAt.Equal(reactivatedAt) {
		t.Errorf("UpdatedAt = %v; want %v", got.UpdatedAt, reactivatedAt)
	}

	staleAt := time.Date(2026, time.November, 6, 11, 0, 0, 0, time.UTC)
	ok, err = store.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusArchived, clientrecord.StatusActive, staleAt)
	if err != nil {
		t.Fatalf("SetStatus with stale from: %v", err)
	}
	if ok {
		t.Fatal("SetStatus with stale from reported true")
	}
	got, found, err = store.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get after stale SetStatus: %v", err)
	}
	if !found {
		t.Fatal("Get did not find the client after stale SetStatus")
	}
	if got.Status != clientrecord.StatusActive {
		t.Errorf("Status = %q after stale SetStatus; want still active", got.Status)
	}
	if got.ArchivedAt != nil {
		t.Errorf("ArchivedAt = %v after stale SetStatus; want still nil", got.ArchivedAt)
	}
	if !got.UpdatedAt.Equal(reactivatedAt) {
		t.Errorf("UpdatedAt = %v after stale SetStatus; want unchanged %v", got.UpdatedAt, reactivatedAt)
	}
}

// appRolePool begins every transaction with SET LOCAL ROLE newmill_app, so the
// store's own statements run as the application role.
type appRolePool struct {
	pool *pgxpool.Pool
}

func (p appRolePool) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func TestUpdateDetailsAndSetStatusAsAppRoleOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA, _ := setupClientDB(ctx, t)

	clientID := newTestUUID(t)
	original := roundTripClient(tenantA, clientID)
	original.Status = clientrecord.StatusActive
	original.ArchivedAt = nil
	ownerStore, err := New(pool)
	if err != nil {
		t.Fatalf("New owner store: %v", err)
	}
	if err := ownerStore.Insert(ctx, original); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	appStore, err := New(appRolePool{pool: pool})
	if err != nil {
		t.Fatalf("New app-role store: %v", err)
	}

	updated := original
	updated.LegalName = "SYNTH-AppRoleUpdated"
	updated.Email = "SYNTH-app-role@example.invalid"
	updated.UpdatedAt = time.Date(2026, time.November, 6, 13, 0, 0, 0, time.UTC)
	ok, err := appStore.UpdateDetails(ctx, updated)
	if err != nil {
		t.Fatalf("UpdateDetails as newmill_app: %v", err)
	}
	if !ok {
		t.Fatal("UpdateDetails as newmill_app reported false")
	}

	archivedAt := time.Date(2026, time.November, 6, 13, 30, 0, 0, time.UTC)
	ok, err = appStore.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusActive, clientrecord.StatusArchived, archivedAt)
	if err != nil {
		t.Fatalf("SetStatus as newmill_app: %v", err)
	}
	if !ok {
		t.Fatal("SetStatus as newmill_app reported false")
	}

	reactivatedAt := time.Date(2026, time.November, 6, 14, 0, 0, 0, time.UTC)
	ok, err = appStore.SetStatus(ctx, tenantA, clientID,
		clientrecord.StatusArchived, clientrecord.StatusActive, reactivatedAt)
	if err != nil {
		t.Fatalf("SetStatus as newmill_app: %v", err)
	}
	if !ok {
		t.Fatal("SetStatus as newmill_app reported false")
	}

	got, found, err := appStore.Get(ctx, tenantA, clientID)
	if err != nil {
		t.Fatalf("Get as newmill_app: %v", err)
	}
	if !found {
		t.Fatal("Get as newmill_app did not find the client")
	}
	if got.LegalName != updated.LegalName {
		t.Errorf("LegalName = %q; want %q", got.LegalName, updated.LegalName)
	}
	if got.Status != clientrecord.StatusActive {
		t.Errorf("Status = %q; want active", got.Status)
	}
	if got.ArchivedAt != nil {
		t.Errorf("ArchivedAt = %v; want nil", got.ArchivedAt)
	}
	if !got.UpdatedAt.Equal(reactivatedAt) {
		t.Errorf("UpdatedAt = %v; want %v", got.UpdatedAt, reactivatedAt)
	}
}
