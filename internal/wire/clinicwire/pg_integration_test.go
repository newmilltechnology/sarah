package clinicwire

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clinical/clinicallayer"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	clinicalwire "newmill-platform/internal/wire/clinical"
	customerswire "newmill-platform/internal/wire/customers"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	"newmill-platform/internal/wire/wireutil"
	coremigrations "newmill-platform/server/migrations"
)

// The skip rules follow the other packages' pg integration tests exactly:
// skip when NEWMILL_TEST_DB_DSN is unset, skip when the newmill_owner and
// newmill_app roles are missing, and take the shared testdb.LockKey advisory
// lock so these tests do not reset the schema under the other packages'.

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

func synthWireCustomer(tenantID string) customers.Customer {
	return customers.Customer{
		TenantID:      tenantID,
		LegalName:     "SYNTH-Iris Callway",
		PreferredName: "SYNTH-Iris C",
		Pronouns:      "SYNTH-she-her",
		DateOfBirth:   time.Date(1990, time.March, 4, 0, 0, 0, 0, time.UTC),
		Phone:         "+1-555-010-0300",
		Email:         "SYNTH-iris@example.invalid",
		AddressLine1:  "40 SYNTH Birch Road",
		City:          "SYNTH Fairhaven",
		Region:        "SYNTH-region",
		PostalCode:    "SYNTH-00002",
		Synthetic:     true,
	}
}

// TestClinicBuildCareTeamVisibility drives a clinic build through the wiring packages:
// the customers, scheduling and clinical modules wired by their real Data
// hooks over one pool, then their Jobs hooks, which run after every Data
// hook and freeze the customers registry. It proves the split end to end
// once the clinical layer has registered its grants and its care-team
// assignment rule in its Data hook: a clinician linked on the client's care
// team can GetSummary the customer, and one not linked gets not_found.
func TestClinicBuildCareTeamVisibility(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	mods := []module.Module{customerswire.Module(), schedulingwire.Module(), clinicalwire.Module()}
	if err := module.Check(coremigrations.FS, mods); err != nil {
		t.Fatalf("module.Check: %v", err)
	}
	merged, err := module.Migrations(coremigrations.FS, mods)
	if err != nil {
		t.Fatalf("module.Migrations: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	tenantID := insertTenant(ctx, t, pool, "SYNTH-wire-tenant-a")
	userAdmin := newTestUUID(t)
	userClinOn := newTestUUID(t)
	userClinOff := newTestUUID(t)
	insertUser(ctx, t, pool, tenantID, userAdmin, "SYNTH-wire-admin-a@example.invalid", "SYNTH Wire Admin A", authz.RoleAdmin)
	insertUser(ctx, t, pool, tenantID, userClinOn, "SYNTH-wire-clin-on@example.invalid", "SYNTH Wire Clinician On", authz.RoleClinician)
	insertUser(ctx, t, pool, tenantID, userClinOff, "SYNTH-wire-clin-off@example.invalid", "SYNTH Wire Clinician Off", authz.RoleClinician)

	// The field key is a random synthetic value, generated fresh per run and
	// never printed.
	fieldKey := make([]byte, 32)
	if _, err := rand.Read(fieldKey); err != nil {
		t.Fatalf("generate field key: %v", err)
	}

	// The build's wiring, as DepsFor and DataDeps run it: every module's Data
	// hook in order, then the Jobs hooks, which freeze what the Data hooks
	// registered.
	deps := server.Deps{Relay: audit.NewRelay(pgstore.New(pool))}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps}
	for _, m := range mods {
		if m.Data == nil {
			continue
		}
		if err := m.Data(c); err != nil {
			t.Fatalf("data hook of module %s: %v", m.Name, err)
		}
	}
	for _, m := range mods {
		if m.Jobs != nil {
			m.Jobs(c)
		}
	}

	clients, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	if !ok {
		t.Fatal("the clinic build published no customer record")
	}
	reg, ok := module.Get[*custsvc.Registry](c, custsvc.ServiceRegistry)
	if !ok {
		t.Fatal("the clinic build published no customers registry")
	}
	// The customers Jobs hook ran after every Data hook, so the registry is
	// frozen: a layer cannot register any more.
	if err := reg.SetWords(custapi.Words{One: "SYNTH-x", Many: "SYNTH-y", Former: "SYNTH-z", InactiveLabel: "SYNTH-w"}); !errors.Is(err, custsvc.ErrRegistryFrozen) {
		t.Fatalf("SetWords after the Jobs hooks = %v; want ErrRegistryFrozen", err)
	}
	// The clinical layer is the one on this base: its words came through its
	// Data hook, with its grants and its care-team assignment rule.
	if reg.Words() != clinicallayer.Words {
		t.Fatalf("registry words = %+v; want the clinical layer's %+v", reg.Words(), clinicallayer.Words)
	}

	admin := staffActor(tenantID, userAdmin, authz.RoleAdmin)
	clinOn := staffActor(tenantID, userClinOn, authz.RoleClinician)
	clinOff := staffActor(tenantID, userClinOff, authz.RoleClinician)

	id, err := clients.CreateCustomer(ctx, tenantID, admin, synthWireCustomer(tenantID))
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}

	if _, err := clients.GetSummary(ctx, tenantID, clinOn, id); !errors.Is(err, custapi.ErrNotFound) {
		t.Fatalf("GetSummary as unlinked clinician = %v; want ErrNotFound", err)
	}

	insertCareTeam(ctx, t, pool, tenantID, userClinOn, id)

	summary, err := clients.GetSummary(ctx, tenantID, clinOn, id)
	if err != nil {
		t.Fatalf("GetSummary as linked clinician: %v", err)
	}
	if summary.ID != id {
		t.Errorf("linked clinician GetSummary ID = %q; want %q", summary.ID, id)
	}
	if _, err := clients.GetSummary(ctx, tenantID, clinOff, id); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary as unlinked clinician = %v; want ErrNotFound", err)
	}
}
