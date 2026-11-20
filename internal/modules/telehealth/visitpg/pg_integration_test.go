package visitpg

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/telehealth"
	telemigrations "newmill-platform/internal/modules/telehealth/migrations"
	"newmill-platform/internal/modules/telehealth/visitsvc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// Every row these tests write is synthetic: SYNTH names, synthetic = true,
// random ids.

func testNow() time.Time { return time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC) }

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setUp(ctx context.Context, t *testing.T) *pgxpool.Pool {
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
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, telemigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	return pool
}

// appPool is a second pool whose sessions run as newmill_app, the role the
// server uses.
func appPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("NEWMILL_TEST_DB_DSN"))
	if err != nil {
		t.Fatal("parse dsn")
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE newmill_app`)
		return err
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("app pool")
	}
	t.Cleanup(p.Close)
	if err := p.Ping(ctx); err != nil {
		t.Skipf("cannot run as newmill_app: %v", err)
	}
	return p
}

type seed struct{ tenant, clinician string }

func seedTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) seed {
	t.Helper()
	s := seed{tenant: newID(t), clinician: newID(t)}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
		s.tenant, "SYNTH-visitpg-"+name); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, s.tenant); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			VALUES ($1, $2, $3, $4, 'clinician', 'SYNTH-unusable-hash', true)`,
			s.clinician, s.tenant, "SYNTH-visitpg-"+name+"@example.invalid", "SYNTH Clinician "+name)
		return err
	})
	if err != nil {
		t.Fatalf("clinician: %v", err)
	}
	return s
}

func visitFor(t *testing.T, s seed, appt string) (telehealth.Visit, []telehealth.JoinToken, string) {
	t.Helper()
	now := testNow()
	v := telehealth.Visit{ID: newID(t), TenantID: s.tenant, AppointmentID: appt, ClinicianID: s.clinician,
		Provider: "fake", ProviderRoom: "fake-room-" + newID(t), Status: telehealth.Scheduled, Synthetic: true, CreatedAt: now, UpdatedAt: now}
	secret, hash, err := telehealth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	_, hash2, err := telehealth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	toks := []telehealth.JoinToken{
		{ID: newID(t), TenantID: s.tenant, VisitID: v.ID, Role: telehealth.ClientRole, Hash: hash, ExpiresAt: now.Add(time.Hour), Synthetic: true},
		{ID: newID(t), TenantID: s.tenant, VisitID: v.ID, Role: telehealth.ClinicianRole, Hash: hash2, ExpiresAt: now.Add(time.Hour), Synthetic: true},
	}
	return v, toks, secret
}

func runContract(ctx context.Context, t *testing.T, owner, use *pgxpool.Pool) {
	a := seedTenant(ctx, t, owner, "a")
	b := seedTenant(ctx, t, owner, "b")
	store, err := New(use)
	if err != nil {
		t.Fatal(err)
	}
	appt := newID(t)
	v, toks, secret := visitFor(t, a, appt)
	if err := store.CreateVisit(ctx, v, toks); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, ok, err := store.GetVisit(ctx, a.tenant, v.ID)
	if err != nil || !ok || got.Status != telehealth.Scheduled || got.ProviderRoom != v.ProviderRoom || !got.CreatedAt.Equal(v.CreatedAt) || got.OpenedAt != nil {
		t.Fatalf("get: %v %v %+v", ok, err, got.String())
	}
	if _, ok, _ := store.GetVisit(ctx, b.tenant, v.ID); ok {
		t.Fatal("another tenant read the visit")
	}
	if live, ok, _ := store.LiveVisit(ctx, a.tenant, appt); !ok || live.ID != v.ID {
		t.Fatal("live visit not found")
	}
	v2, toks2, _ := visitFor(t, a, appt)
	if err := store.CreateVisit(ctx, v2, toks2); !errors.Is(err, visitsvc.ErrLiveVisitExists) {
		t.Fatalf("second live visit: %v", err)
	}
	tok, ok, err := store.TokenByHash(ctx, a.tenant, telehealth.HashToken(secret))
	if err != nil || !ok || tok.ID != toks[0].ID || tok.Role != telehealth.ClientRole || tok.Hash != toks[0].Hash || tok.UsedAt != nil {
		t.Fatalf("token by hash: %v %v", ok, err)
	}
	if _, ok, _ := store.TokenByHash(ctx, b.tenant, telehealth.HashToken(secret)); ok {
		t.Fatal("another tenant found the token")
	}
	var wins int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := store.UseToken(ctx, a.tenant, tok.ID, testNow()); err == nil && ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d uses won", wins)
	}
	tok, _, _ = store.TokenByHash(ctx, a.tenant, telehealth.HashToken(secret))
	if tok.UsedAt == nil || !tok.UsedAt.Equal(testNow()) {
		t.Fatal("used_at not stored")
	}
	opened, ended := testNow().Add(time.Minute), testNow().Add(40*time.Minute)
	v.Status, v.OpenedAt, v.EndedAt, v.UpdatedAt = telehealth.Ended, &opened, &ended, ended
	if err := store.UpdateVisit(ctx, v); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _, _ = store.GetVisit(ctx, a.tenant, v.ID)
	if got.Status != telehealth.Ended || !got.OpenedAt.Equal(opened) || !got.EndedAt.Equal(ended) {
		t.Fatal("update not stored")
	}
	if _, ok, _ := store.LiveVisit(ctx, a.tenant, appt); ok {
		t.Fatal("an ended visit is live")
	}
	if err := store.CreateVisit(ctx, v2, toks2); err != nil {
		t.Fatalf("new visit after the first ended: %v", err)
	}
	missing := v
	missing.ID = newID(t)
	if err := store.UpdateVisit(ctx, missing); !errors.Is(err, visitsvc.ErrStoreNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	cross := v
	cross.TenantID = b.tenant
	if err := store.UpdateVisit(ctx, cross); !errors.Is(err, visitsvc.ErrStoreNotFound) {
		t.Fatalf("cross-tenant update: %v", err)
	}
	notSynth := v2
	notSynth.Synthetic = false
	if err := store.CreateVisit(ctx, notSynth, nil); !errors.Is(err, visitsvc.ErrNotSynthetic) {
		t.Fatal("non-synthetic visit accepted")
	}
}

func TestStoreContractAsOwner(t *testing.T) {
	ctx := context.Background()
	pool := setUp(ctx, t)
	runContract(ctx, t, pool, pool)
}

func TestStoreContractAsApp(t *testing.T) {
	ctx := context.Background()
	pool := setUp(ctx, t)
	runContract(ctx, t, pool, appPool(ctx, t))
}

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type team struct{}

func (team) OnCareTeam(string, string, string) bool { return true }

type appts struct{ a visitsvc.Appointment }

func (x appts) Appointment(ctx context.Context, tenantID, id string) (visitsvc.Appointment, bool, error) {
	return x.a, tenantID == x.a.TenantID && id == x.a.ID, nil
}

// The visit service runs its whole flow over the PostgreSQL store.
func TestServiceOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := setUp(ctx, t)
	a := seedTenant(ctx, t, pool, "svc")
	store, err := New(appPool(ctx, t))
	if err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(telehealth.Settings()...); err != nil {
		t.Fatal(err)
	}
	sets := settings.NewMemoryStore()
	if err := sets.Put(ctx, a.tenant, telehealth.KeyEnabled, "true", a.clinician, testNow()); err != nil {
		t.Fatal(err)
	}
	w := audit.NewWriter(audit.NewMemoryStore())
	g, err := guard.New(policies{}, w, "test")
	if err != nil {
		t.Fatal(err)
	}
	ap := visitsvc.Appointment{ID: newID(t), TenantID: a.tenant, ClinicianID: a.clinician, ClientRef: newID(t),
		Start: testNow(), End: testNow().Add(50 * time.Minute), Bookable: true, Synthetic: true}
	svc, err := visitsvc.New(store, appts{ap}, g, w, &settings.Settings{Registry: reg, Store: sets}, telehealth.NewFakeProvider(), testNow)
	if err != nil {
		t.Fatal(err)
	}
	actor := authz.Actor{TenantID: a.tenant, UserID: a.clinician, Role: authz.RoleClinician, MFAVerified: true}
	o, err := svc.Open(ctx, actor, ap.ID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := svc.Open(ctx, actor, ap.ID); err != visitsvc.ErrConflict {
		t.Fatalf("second open: %v", err)
	}
	j, err := svc.Join(ctx, a.tenant, o.ClientSecret)
	if err != nil || j.Visit.Status != telehealth.Waiting {
		t.Fatalf("join: %v", err)
	}
	if _, err := svc.Join(ctx, a.tenant, o.ClientSecret); err != visitsvc.ErrLinkRefused {
		t.Fatal("link used twice")
	}
	if v, err := svc.Admit(ctx, actor, o.Visit.ID); err != nil || v.Status != telehealth.InProgress {
		t.Fatalf("admit: %v", err)
	}
	if v, err := svc.End(ctx, actor, o.Visit.ID); err != nil || v.Status != telehealth.Ended {
		t.Fatalf("end: %v", err)
	}
	got, _, _ := store.GetVisit(ctx, a.tenant, o.Visit.ID)
	if got.Status != telehealth.Ended || got.OpenedAt == nil || got.EndedAt == nil {
		t.Fatal("final state not stored")
	}
}
