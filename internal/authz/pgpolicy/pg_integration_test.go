package pgpolicy

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

type fixture struct {
	pool           *pgxpool.Pool
	tenantA        string
	tenantB        string
	tenantBad      string
	clinicianA     string
	clinicianB     string
	clientA        string
	clientB        string
	clientUnlisted string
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

func resetDB(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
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

func insertTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, id, name string, hipaa bool, switchesJSON string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic)
			 VALUES ($1, $2, $3, $4::jsonb, true)`,
			id, name, hipaa, switchesJSON)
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

func insertCareTeam(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, clientRef string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO care_team (tenant_id, clinician_id, client_ref, activated_at) VALUES ($1, $2, $3, now())`,
			tenantID, clinicianID, clientRef)
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic care team row: %v", err)
	}
}

func setupPolicyDB(ctx context.Context, t *testing.T) fixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	resetDB(ctx, t, pool)
	t.Cleanup(func() { resetDB(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, coremigrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	fx := fixture{pool: pool}
	fx.tenantA = newTestUUID(t)
	fx.tenantB = newTestUUID(t)
	fx.tenantBad = newTestUUID(t)
	fx.clinicianA = newTestUUID(t)
	fx.clinicianB = newTestUUID(t)
	// client_ref is a uuid since migration 0009.
	fx.clientA = newTestUUID(t)
	fx.clientB = newTestUUID(t)
	fx.clientUnlisted = newTestUUID(t)

	insertTenant(ctx, t, pool, fx.tenantA, "SYNTH-policy-tenant-a", true, `{"min_necessary":"lower"}`)
	insertTenant(ctx, t, pool, fx.tenantB, "SYNTH-policy-tenant-b", false, `{}`)
	insertTenant(ctx, t, pool, fx.tenantBad, "SYNTH-policy-tenant-bad", true, `[]`)

	insertClinician(ctx, t, pool, fx.tenantA, fx.clinicianA, "SYNTH-clinician-a@example.invalid")
	insertClinician(ctx, t, pool, fx.tenantB, fx.clinicianB, "SYNTH-clinician-b@example.invalid")

	insertCareTeam(ctx, t, pool, fx.tenantA, fx.clinicianA, fx.clientA)
	insertCareTeam(ctx, t, pool, fx.tenantB, fx.clinicianB, fx.clientB)

	return fx
}

func TestPolicyReadsTenantSwitchesAndHIPAAOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)
	src := New(fx.pool)

	pA, err := src.Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy tenant A: %v", err)
	}
	if pA.Tenant.ID != fx.tenantA {
		t.Errorf("tenant A policy ID = %q; want %q", pA.Tenant.ID, fx.tenantA)
	}
	if !pA.Tenant.HIPAACovered {
		t.Error("tenant A policy HIPAACovered = false; want true")
	}
	if pA.Tenant.Switches.MinNecessary != switches.Lower {
		t.Errorf("tenant A min_necessary = %v; want lower", pA.Tenant.Switches.MinNecessary)
	}
	if pA.Tenant.Switches.MFA != switches.Full ||
		pA.Tenant.Switches.IdleLogoff != switches.Full ||
		pA.Tenant.Switches.AuditReads != switches.Full ||
		pA.Tenant.Switches.BreakGlassReview != switches.Full ||
		pA.Tenant.Switches.Retention != switches.Full ||
		pA.Tenant.Switches.NotificationContent != switches.Full {
		t.Errorf("tenant A omitted switches did not decode to Full: %+v", pA.Tenant.Switches)
	}

	pB, err := src.Policy(ctx, fx.tenantB)
	if err != nil {
		t.Fatalf("Policy tenant B: %v", err)
	}
	if pB.Tenant.ID != fx.tenantB {
		t.Errorf("tenant B policy ID = %q; want %q", pB.Tenant.ID, fx.tenantB)
	}
	if pB.Tenant.HIPAACovered {
		t.Error("tenant B policy HIPAACovered = true; want false")
	}
	if pB.Tenant.Switches != switches.Defaults() {
		t.Errorf("tenant B switches = %+v; want defaults", pB.Tenant.Switches)
	}
}

func TestCareTeamMembershipOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)
	src := New(fx.pool)

	pA, err := src.Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy tenant A: %v", err)
	}
	if !pA.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientA) {
		t.Error("tenant A care team does not report the loaded (clinician A, client A) pair")
	}
	if pA.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientUnlisted) {
		t.Error("tenant A care team reports an unlisted client")
	}
	if pA.CareTeam.OnCareTeam(fx.tenantB, fx.clinicianA, fx.clientA) {
		t.Error("tenant A care team reports a pair when asked with tenant B's id")
	}
	if pA.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianB, fx.clientB) {
		t.Error("tenant A care team reports tenant B's loaded pair")
	}

	pB, err := src.Policy(ctx, fx.tenantB)
	if err != nil {
		t.Fatalf("Policy tenant B: %v", err)
	}
	if !pB.CareTeam.OnCareTeam(fx.tenantB, fx.clinicianB, fx.clientB) {
		t.Error("tenant B care team does not report its loaded (clinician B, client B) pair")
	}
	if pB.CareTeam.OnCareTeam(fx.tenantB, fx.clinicianB, fx.clientA) {
		t.Error("tenant B care team reports tenant A's client")
	}
	if pB.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianB, fx.clientB) {
		t.Error("tenant B care team reports a pair when asked with tenant A's id")
	}
}

func TestUnknownTenantReturnsErrTenantNotFoundOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)
	unknown := newTestUUID(t)

	got, err := New(fx.pool).Policy(ctx, unknown)
	if !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("Policy unknown tenant = %v; want ErrTenantNotFound", err)
	}
	if got.Tenant.ID != "" || got.CareTeam != nil {
		t.Errorf("unknown tenant returned non-zero policy %+v; want zero policy", got)
	}
}

func TestBadSwitchesReturnsErrBadSwitchesOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)

	got, err := New(fx.pool).Policy(ctx, fx.tenantBad)
	if !errors.Is(err, ErrBadSwitches) {
		t.Fatalf("Policy tenant with bad switches = %v; want ErrBadSwitches", err)
	}
	if got.Tenant.ID != "" || got.CareTeam != nil {
		t.Errorf("bad switches returned non-zero policy %+v; want zero policy", got)
	}
}

func TestDecideMatchesHandBuiltPolicyOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)

	pol, err := New(fx.pool).Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy tenant A: %v", err)
	}

	team := newCareTeam(fx.tenantA)
	team.add(fx.clinicianA, fx.clientA)
	hand := authz.Policy{
		Tenant: switches.Tenant{
			ID:           fx.tenantA,
			HIPAACovered: true,
			Switches:     switches.Set{MinNecessary: switches.Lower},
		},
		CareTeam: team,
	}

	clinician := authz.Actor{
		TenantID:    fx.tenantA,
		UserID:      fx.clinicianA,
		Role:        authz.RoleClinician,
		MFAVerified: true,
	}
	allowedObj := authz.Object{
		TenantID:  fx.tenantA,
		Type:      "SYNTH_note",
		ID:        "SYNTH-0001",
		ClientRef: fx.clientA,
	}
	deniedObj := authz.Object{
		TenantID:  fx.tenantA,
		Type:      "SYNTH_note",
		ID:        "SYNTH-0002",
		ClientRef: fx.clientUnlisted,
	}

	allowed := pol.Decide(clinician, authz.ActionRead, allowedObj, phiguard.P1)
	handAllowed := hand.Decide(clinician, authz.ActionRead, allowedObj, phiguard.P1)
	if allowed != handAllowed {
		t.Errorf("allowed decision from loaded policy = %+v; hand-built = %+v", allowed, handAllowed)
	}
	if !allowed.Allowed {
		t.Errorf("loaded policy denied the allowed case: %+v", allowed)
	}

	denied := pol.Decide(clinician, authz.ActionWrite, deniedObj, phiguard.P1)
	handDenied := hand.Decide(clinician, authz.ActionWrite, deniedObj, phiguard.P1)
	if denied != handDenied {
		t.Errorf("denied decision from loaded policy = %+v; hand-built = %+v", denied, handDenied)
	}
	if denied.Allowed {
		t.Errorf("loaded policy allowed the denied case: %+v", denied)
	}
}

// endCareTeam ends tenantID's membership of (clinicianID, clientRef).
func endCareTeam(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, clinicianID, clientRef string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE care_team SET ended_at = now() WHERE tenant_id = $1 AND clinician_id = $2 AND client_ref = $3 AND ended_at IS NULL`,
			tenantID, clinicianID, clientRef)
		if err == nil && tag.RowsAffected() != 1 {
			t.Errorf("ending the membership changed %d rows; want 1", tag.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatalf("end synthetic care team row: %v", err)
	}
}

func TestEndedMembershipGrantsNothingOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)
	src := New(fx.pool)

	endCareTeam(ctx, t, fx.pool, fx.tenantA, fx.clinicianA, fx.clientA)

	pAll, err := src.Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy: %v", err)
	}
	if pAll.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientA) {
		t.Error("Policy still reports an ended membership")
	}
	pFor, err := src.PolicyFor(ctx, fx.tenantA, fx.clinicianA)
	if err != nil {
		t.Fatalf("PolicyFor: %v", err)
	}
	if pFor.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientA) {
		t.Error("PolicyFor still reports an ended membership")
	}

	// A new active membership after the ended one counts again.
	insertCareTeam(ctx, t, fx.pool, fx.tenantA, fx.clinicianA, fx.clientA)
	pFor, err = src.PolicyFor(ctx, fx.tenantA, fx.clinicianA)
	if err != nil {
		t.Fatalf("PolicyFor after re-adding: %v", err)
	}
	if !pFor.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientA) {
		t.Error("PolicyFor does not report the membership added again after the ended one")
	}
}

func TestPolicyForIgnoresOtherCliniciansOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupPolicyDB(ctx, t)
	other := newTestUUID(t)
	insertClinician(ctx, t, fx.pool, fx.tenantA, other, "SYNTH-clinician-a2@example.invalid")
	insertCareTeam(ctx, t, fx.pool, fx.tenantA, other, fx.clientUnlisted)
	src := New(fx.pool)

	pFor, err := src.PolicyFor(ctx, fx.tenantA, fx.clinicianA)
	if err != nil {
		t.Fatalf("PolicyFor: %v", err)
	}
	if !pFor.CareTeam.OnCareTeam(fx.tenantA, fx.clinicianA, fx.clientA) {
		t.Error("PolicyFor does not report the clinician's own membership")
	}
	if pFor.CareTeam.OnCareTeam(fx.tenantA, other, fx.clientUnlisted) {
		t.Error("PolicyFor loaded another clinician's membership")
	}
	if !pFor.Tenant.HIPAACovered || pFor.Tenant.ID != fx.tenantA {
		t.Errorf("PolicyFor tenant = %+v; want tenant A's", pFor.Tenant)
	}

	pAll, err := src.Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy: %v", err)
	}
	if !pAll.CareTeam.OnCareTeam(fx.tenantA, other, fx.clientUnlisted) {
		t.Error("Policy without a clinician dropped the other clinician's membership")
	}
}
