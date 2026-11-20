package clientint

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientpg"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	clientmigrations "newmill-platform/internal/modules/clientrecord/migrations"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)

	_ clientapi.Reader     = (*clientsvc.Service)(nil)
	_ clientapi.Lister     = (*clientsvc.Service)(nil)
	_ clientsvc.Store      = (*clientpg.Store)(nil)
	_ clientsvc.ListStore  = (*clientpg.Store)(nil)
	_ clientsvc.WriteStore = (*clientpg.Store)(nil)
	_ audit.Store          = (*pgstore.Store)(nil)
)

// The stack these end-to-end tests drive is the real one: clientpg.Store over
// the module's clients tables, pgpolicy.Source for the tenant's switches and
// care team, audit.NewWriter over pgstore.Store for the audit chain, and
// clientsvc.Service tying them together. Everything runs over one pool against
// the merged core and module migrations.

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

// testPool, lockTestDB and requireRoles follow clientpg's integration-test skip
// rules exactly: skip when NEWMILL_TEST_DB_DSN is unset, skip when the
// newmill_owner and newmill_app roles are missing, and take the shared
// testdb.LockKey advisory lock so these tests do not reset the schema under the
// other packages'.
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

// mergedFS is migrate.Merge of the core and the Client Record module migration
// file systems, applied as one ordered set against one schema_migrations table.
func mergedFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, clientmigrations.FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, clientrecord FS): %v", err)
	}
	return merged
}

// insertTenant inserts a synthetic tenant as the owner (the tenants table has no
// row level security). The switches column is a jsonb object; '{}' is a valid
// switches value that pgpolicy decodes into a switches.Set at every switch Full.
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

// insertUser inserts a synthetic user as the owner. The users table forces row
// level security, so the insert runs inside tenancy.WithTenant for the tenant it
// belongs to. password_hash is a fixed non-secret placeholder that is clearly
// not a real hash.
func insertUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, userID, email, displayName string, role authz.Role) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			 VALUES ($1, $2, $3, $4, $5, $6, true)`,
			userID, tenantID, email, displayName, string(role), "SYNTH-not-a-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic user: %v", err)
	}
}

// insertCareTeam links a clinician to a client as the owner, inside
// tenancy.WithTenant for the tenant (care_team forces row level security).
// clientRef is the client's id.
func insertCareTeam(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, clientRef string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO care_team (tenant_id, clinician_id, client_ref, activated_at) VALUES ($1, $2, $3, now())`,
			tenantID, clinicianID, clientRef)
		return err
	})
	if err != nil {
		t.Fatalf("insert care team link: %v", err)
	}
}

func staffActor(tenantID, userID string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: tenantID, UserID: userID, Role: role, MFAVerified: true}
}

// The synthetic PHI one client record carries. Every value starts with SYNTH and
// the emails use example.invalid. These same values are what the audit-chain test
// asserts never appear in any audit event.
func synthClient(tenantID string) clientrecord.Client {
	return clientrecord.Client{
		TenantID:      tenantID,
		LegalName:     "SYNTH-Ava Lawson",
		PreferredName: "SYNTH-Ava L",
		Pronouns:      "SYNTH-she-her",
		DateOfBirth:   time.Date(1985, time.May, 6, 0, 0, 0, 0, time.UTC),
		Phone:         "+1-555-010-0100",
		Email:         "SYNTH-ava@example.invalid",
		AddressLine1:  "12 SYNTH Maple Street",
		AddressLine2:  "SYNTH-unit-3",
		City:          "SYNTH Springfield",
		Region:        "SYNTH-region",
		PostalCode:    "SYNTH-00001",
		ContactPrefs: clientrecord.ContactPrefs{
			Channels:       []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS},
			AllowVoicemail: true,
		},
		EmergencyContact: clientrecord.EmergencyContact{
			Name:         "SYNTH-Bo Lawson",
			Relationship: "SYNTH-spouse",
			Phone:        "+1-555-010-0200",
		},
		Synthetic: true,
	}
}

// updatedClient is the same record with its contact details changed; it is what
// the front desk writes and reads back in the update and archive tests.
func updatedClient(tenantID, clientID string) clientrecord.Client {
	c := synthClient(tenantID)
	c.ID = clientID
	c.LegalName = "SYNTH-Ava Updated"
	c.PreferredName = "SYNTH-Ava Updated Preferred"
	c.Phone = "+1-555-010-0199"
	c.Email = "SYNTH-ava-updated@example.invalid"
	return c
}

// clientSecrets lists the synthetic names, emails and phones that appear on the
// created record and in the front desk update. No audit event may carry any of
// them.
func clientSecrets() []string {
	created := synthClient("00000000-0000-4000-8000-000000000000")
	updated := updatedClient("00000000-0000-4000-8000-000000000000", "00000000-0000-4000-8000-000000000000")
	return []string{
		created.LegalName, created.PreferredName, created.Pronouns,
		created.Phone, created.Email,
		created.AddressLine1, created.AddressLine2, created.City, created.Region, created.PostalCode,
		created.EmergencyContact.Name, created.EmergencyContact.Relationship, created.EmergencyContact.Phone,
		updated.LegalName, updated.PreferredName, updated.Phone, updated.Email,
	}
}

// userSecrets lists the synthetic display names and emails of every user these
// tests insert.
func userSecrets(e env) []string {
	return []string{
		"SYNTH Admin A", "SYNTH-admin-a@example.invalid",
		"SYNTH Clinician A", "SYNTH-clinician-a@example.invalid",
		"SYNTH Front Desk A", "SYNTH-front-desk-a@example.invalid",
		"SYNTH Admin B", "SYNTH-admin-b@example.invalid",
	}
}

// env is the full stack over a freshly reset, migrated and seeded database,
// shared by the steps of one test function.
type env struct {
	pool       *pgxpool.Pool
	store      *clientpg.Store
	svc        *clientsvc.Service
	auditStore *pgstore.Store
	tenantA    string
	tenantB    string
	adminA     authz.Actor
	clinicianA authz.Actor
	frontDeskA authz.Actor
	adminB     authz.Actor
}

// setupEnv resets the shared test schema, applies the merged core and module
// migrations, and as the owner inserts tenants A and B and their synthetic
// users. Every test calls it, so it never relies on another test's data.
func setupEnv(ctx context.Context, t *testing.T) env {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, mergedFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	tenantA := insertTenant(ctx, t, pool, "SYNTH-clientint-tenant-a")
	tenantB := insertTenant(ctx, t, pool, "SYNTH-clientint-tenant-b")

	userAdminA := newTestUUID(t)
	userClinicianA := newTestUUID(t)
	userFrontDeskA := newTestUUID(t)
	userAdminB := newTestUUID(t)
	insertUser(ctx, t, pool, tenantA, userAdminA, "SYNTH-admin-a@example.invalid", "SYNTH Admin A", authz.RoleAdmin)
	insertUser(ctx, t, pool, tenantA, userClinicianA, "SYNTH-clinician-a@example.invalid", "SYNTH Clinician A", authz.RoleClinician)
	insertUser(ctx, t, pool, tenantA, userFrontDeskA, "SYNTH-front-desk-a@example.invalid", "SYNTH Front Desk A", authz.RoleFrontDesk)
	insertUser(ctx, t, pool, tenantB, userAdminB, "SYNTH-admin-b@example.invalid", "SYNTH Admin B", authz.RoleAdmin)

	store, err := clientpg.New(pool)
	if err != nil {
		t.Fatalf("clientpg.New: %v", err)
	}
	policies := pgpolicy.New(pool)
	auditStore := pgstore.New(pool)
	writer := audit.NewWriter(auditStore)
	svc, err := clientsvc.New(store, policies, writer)
	if err != nil {
		t.Fatalf("clientsvc.New: %v", err)
	}

	return env{
		pool:       pool,
		store:      store,
		svc:        svc,
		auditStore: auditStore,
		tenantA:    tenantA,
		tenantB:    tenantB,
		adminA:     staffActor(tenantA, userAdminA, authz.RoleAdmin),
		clinicianA: staffActor(tenantA, userClinicianA, authz.RoleClinician),
		frontDeskA: staffActor(tenantA, userFrontDeskA, authz.RoleFrontDesk),
		adminB:     staffActor(tenantB, userAdminB, authz.RoleAdmin),
	}
}

// createClient creates a synthetic client in tenant A as admin and returns its
// id.
func createClient(ctx context.Context, t *testing.T, e env) string {
	t.Helper()
	id, err := e.svc.CreateClient(ctx, e.tenantA, e.adminA, synthClient(e.tenantA))
	if err != nil {
		t.Fatalf("CreateClient: %v", err)
	}
	if len(id) != 36 {
		t.Fatalf("CreateClient returned id %q; want a uuid", id)
	}
	return id
}

func summaryIDs(list []clientapi.ClientSummary) map[string]bool {
	seen := make(map[string]bool, len(list))
	for _, s := range list {
		seen[s.ID] = true
	}
	return seen
}

// TestClientRecordAdminCreateReadList is test 1: an admin in A creates a client
// and reads it back by id and in the list.
func TestClientRecordAdminCreateReadList(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	summary, err := e.svc.GetClientSummary(ctx, e.tenantA, e.adminA, id)
	if err != nil {
		t.Fatalf("GetClientSummary as admin: %v", err)
	}
	if summary.ID != id {
		t.Errorf("GetClientSummary ID = %q; want %q", summary.ID, id)
	}
	if summary.Status != clientrecord.StatusActive {
		t.Errorf("GetClientSummary Status = %q; want active", summary.Status)
	}

	list, err := e.svc.ListClientSummaries(ctx, e.tenantA, e.adminA)
	if err != nil {
		t.Fatalf("ListClientSummaries as admin: %v", err)
	}
	if !summaryIDs(list)[id] {
		t.Errorf("ListClientSummaries = %v; want it to contain the created id %q", list, id)
	}
}

// TestClientRecordFrontDeskReadAndUpdate is test 2: the front desk can list and
// read the client and its UpdateDetails is visible in a later read.
func TestClientRecordFrontDeskReadAndUpdate(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	list, err := e.svc.ListClientSummaries(ctx, e.tenantA, e.frontDeskA)
	if err != nil {
		t.Fatalf("ListClientSummaries as front desk: %v", err)
	}
	if !summaryIDs(list)[id] {
		t.Fatalf("front desk list = %v; want it to contain %q", list, id)
	}
	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.frontDeskA, id); err != nil {
		t.Fatalf("GetClientSummary as front desk: %v", err)
	}

	update := updatedClient(e.tenantA, id)
	if err := e.svc.UpdateDetails(ctx, e.tenantA, e.frontDeskA, update); err != nil {
		t.Fatalf("UpdateDetails as front desk: %v", err)
	}

	after, err := e.svc.GetClientSummary(ctx, e.tenantA, e.frontDeskA, id)
	if err != nil {
		t.Fatalf("GetClientSummary after update: %v", err)
	}
	if after.DisplayName != update.PreferredName {
		t.Errorf("DisplayName after update = %q; want %q", after.DisplayName, update.PreferredName)
	}
}

// TestClientRecordCareTeamVisibility is test 3: a clinician in A is refused the
// client until a care_team row links them, and the list never shows an unlinked
// client.
func TestClientRecordCareTeamVisibility(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.clinicianA, id); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("GetClientSummary as unlinked clinician = %v; want ErrNotFound", err)
	}
	before, err := e.svc.ListClientSummaries(ctx, e.tenantA, e.clinicianA)
	if err != nil {
		t.Fatalf("ListClientSummaries as unlinked clinician: %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("unlinked clinician list = %v; want empty", before)
	}
	if summaryIDs(before)[id] {
		t.Fatalf("unlinked clinician list shows the client they are not linked to")
	}

	insertCareTeam(ctx, t, e.pool, e.tenantA, e.clinicianA.UserID, id)

	summary, err := e.svc.GetClientSummary(ctx, e.tenantA, e.clinicianA, id)
	if err != nil {
		t.Fatalf("GetClientSummary as linked clinician: %v", err)
	}
	if summary.ID != id {
		t.Errorf("linked clinician GetClientSummary ID = %q; want %q", summary.ID, id)
	}
	after, err := e.svc.ListClientSummaries(ctx, e.tenantA, e.clinicianA)
	if err != nil {
		t.Fatalf("ListClientSummaries as linked clinician: %v", err)
	}
	if !summaryIDs(after)[id] {
		t.Errorf("linked clinician list = %v; want it to contain %q", after, id)
	}
}

// TestClientRecordTenantIsolation is test 4: an admin in B is refused A's client
// and sees an empty list of B's own tenants clients.
func TestClientRecordTenantIsolation(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.adminB, id); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("admin B reading A's client = %v; want ErrNotFound", err)
	}
	listB, err := e.svc.ListClientSummaries(ctx, e.tenantB, e.adminB)
	if err != nil {
		t.Fatalf("admin B listing own tenant: %v", err)
	}
	if listB == nil {
		t.Fatal("admin B list is nil; want an empty slice")
	}
	if len(listB) != 0 {
		t.Errorf("admin B list = %v; want empty", listB)
	}
	if summaryIDs(listB)[id] {
		t.Errorf("admin B list shows tenant A client %q", id)
	}
}

// TestClientRecordArchiveLifecycle is test 5: the front desk cannot archive, an
// admin archives, the archived record refuses the front desk's update, an admin
// reactivates and the update works again. The steps share one setup and run in
// order.
func TestClientRecordArchiveLifecycle(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	t.Run("front desk cannot archive", func(t *testing.T) {
		err := e.svc.SetStatus(ctx, e.tenantA, e.frontDeskA, id, clientrecord.StatusArchived)
		if got := phiguard.ClientOf(err).Code; got != phiguard.ErrForbidden {
			t.Fatalf("front desk SetStatus code = %q; want forbidden", got)
		}
	})
	t.Run("admin archives", func(t *testing.T) {
		if err := e.svc.SetStatus(ctx, e.tenantA, e.adminA, id, clientrecord.StatusArchived); err != nil {
			t.Fatalf("admin SetStatus to archived: %v", err)
		}
	})
	t.Run("front desk update on archived is refused", func(t *testing.T) {
		err := e.svc.UpdateDetails(ctx, e.tenantA, e.frontDeskA, updatedClient(e.tenantA, id))
		if !errors.Is(err, clientsvc.ErrArchived) {
			t.Fatalf("front desk UpdateDetails on archived = %v; want ErrArchived", err)
		}
	})
	t.Run("admin reactivates", func(t *testing.T) {
		if err := e.svc.SetStatus(ctx, e.tenantA, e.adminA, id, clientrecord.StatusActive); err != nil {
			t.Fatalf("admin SetStatus to active: %v", err)
		}
	})
	t.Run("front desk update works again", func(t *testing.T) {
		update := updatedClient(e.tenantA, id)
		if err := e.svc.UpdateDetails(ctx, e.tenantA, e.frontDeskA, update); err != nil {
			t.Fatalf("front desk UpdateDetails after reactivation: %v", err)
		}
		after, err := e.svc.GetClientSummary(ctx, e.tenantA, e.frontDeskA, id)
		if err != nil {
			t.Fatalf("GetClientSummary after reactivation: %v", err)
		}
		if after.Status != clientrecord.StatusActive {
			t.Errorf("Status after reactivation = %q; want active", after.Status)
		}
		if after.DisplayName != update.PreferredName {
			t.Errorf("DisplayName after reactivation = %q; want %q", after.DisplayName, update.PreferredName)
		}
	})
}

// eventFields returns every string field of an audit event the tests inspect.
func eventFields(e audit.Event) []string {
	return []string{
		e.TenantID, e.ActorUserID, e.Action, e.ObjectType, e.ObjectID,
		e.Outcome, e.Source, e.PrevHash, e.Hash,
	}
}

// TestClientRecordAuditChain is test 6: the audit chain for tenant A verifies,
// every event carries the fixed labels and an id, no event carries any synthetic
// PHI, and tenant B's chain holds only B's own events.
func TestClientRecordAuditChain(t *testing.T) {
	ctx := context.Background()
	e := setupEnv(ctx, t)
	id := createClient(ctx, t, e)

	// Generate a spread of events in A's chain: reads, a list, an update, a
	// denied clinician read, and a cross-tenant read by admin B (which lands in
	// B's chain).
	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.adminA, id); err != nil {
		t.Fatalf("admin read: %v", err)
	}
	if _, err := e.svc.ListClientSummaries(ctx, e.tenantA, e.adminA); err != nil {
		t.Fatalf("admin list: %v", err)
	}
	if err := e.svc.UpdateDetails(ctx, e.tenantA, e.frontDeskA, updatedClient(e.tenantA, id)); err != nil {
		t.Fatalf("front desk update: %v", err)
	}
	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.clinicianA, id); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("unlinked clinician read = %v; want ErrNotFound", err)
	}
	if _, err := e.svc.GetClientSummary(ctx, e.tenantA, e.adminB, id); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("admin B reading A's client = %v; want ErrNotFound", err)
	}

	secrets := append(clientSecrets(), userSecrets(e)...)

	chainA, err := e.auditStore.All(ctx, e.tenantA)
	if err != nil {
		t.Fatalf("All tenant A: %v", err)
	}
	if len(chainA) == 0 {
		t.Fatal("tenant A chain is empty; want the create/read/list/update/denied events")
	}
	if ok, firstBad := audit.Verify(chainA); !ok {
		t.Fatalf("tenant A chain does not verify, first bad event %d", firstBad)
	}
	for i, ev := range chainA {
		if ev.TenantID == "" {
			t.Errorf("event %d has an empty TenantID", i)
		}
		if ev.TenantID != e.tenantA {
			t.Errorf("event %d TenantID = %q; want tenant A", i, ev.TenantID)
		}
		if ev.ObjectType != "client_record" {
			t.Errorf("event %d ObjectType = %q; want client_record", i, ev.ObjectType)
		}
		if ev.Source != "clientsvc" {
			t.Errorf("event %d Source = %q; want clientsvc", i, ev.Source)
		}
		for _, field := range eventFields(ev) {
			if strings.Contains(field, "SYNTH") {
				t.Errorf("event %d field %q carries a SYNTH value", i, field)
			}
			for _, secret := range secrets {
				if secret != "" && strings.Contains(field, secret) {
					t.Errorf("event %d field %q carries PHI %q", i, field, secret)
				}
			}
		}
	}

	chainB, err := e.auditStore.All(ctx, e.tenantB)
	if err != nil {
		t.Fatalf("All tenant B: %v", err)
	}
	if len(chainB) == 0 {
		t.Fatal("tenant B chain is empty; want the cross-tenant refusal event")
	}
	if ok, firstBad := audit.Verify(chainB); !ok {
		t.Fatalf("tenant B chain does not verify, first bad event %d", firstBad)
	}
	for i, ev := range chainB {
		if ev.TenantID != e.tenantB {
			t.Errorf("tenant B chain event %d TenantID = %q; want only B's events", i, ev.TenantID)
		}
	}
}
