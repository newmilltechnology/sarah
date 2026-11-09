package pgsession

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

const advisoryLockKey = "newmill-platform integration tests"

type testFixture struct {
	pool    *pgxpool.Pool
	tenantA string
	tenantB string
	userA   string
	userB   string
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
		t.Fatal("ping test database failed")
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
	var db string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&db); err != nil {
		t.Fatalf("check current database: %v", err)
	}
	if db != "newmill_test" {
		t.Fatalf("refusing to drop tables: current database is %q, want newmill_test", db)
	}
	rows, err := pool.Query(ctx, `
		SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relowner = (SELECT oid FROM pg_roles WHERE rolname = current_user)
		  AND c.relkind IN ('r', 'p')
	`)
	if err != nil {
		t.Fatalf("list tables to drop: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables to drop: %v", err)
	}
	if len(names) == 0 {
		return
	}
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, pgx.Identifier{name}.Sanitize())
	}
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS `+strings.Join(quoted, ", ")+` CASCADE`); err != nil {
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

func insertSyntheticTenantAndUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, userID, tenantName, email string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenantID, tenantName); err != nil {
			return fmt.Errorf("insert tenant: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, false, true)`,
			userID, tenantID, email, "SYNTH User", "SYNTH-not-a-real-password-hash"); err != nil {
			return fmt.Errorf("insert user: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert synthetic tenant and user: %v", err)
	}
}

func setupSessionsDB(ctx context.Context, t *testing.T) testFixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	fx := testFixture{pool: pool}
	fx.tenantA = newTestUUID(t)
	fx.tenantB = newTestUUID(t)
	fx.userA = newTestUUID(t)
	fx.userB = newTestUUID(t)
	insertSyntheticTenantAndUser(ctx, t, pool, fx.tenantA, fx.userA, "SYNTH-tenant-a", "SYNTH-user-a@example.invalid")
	insertSyntheticTenantAndUser(ctx, t, pool, fx.tenantB, fx.userB, "SYNTH-tenant-b", "SYNTH-user-b@example.invalid")
	return fx
}

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

var integrationStart = time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)

func TestManagerLifecycleOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	got, err := m.Check(ctx, token)
	if err != nil {
		t.Fatalf("Check after Start: %v", err)
	}
	if got.TenantID != fx.tenantA || got.UserID != fx.userA {
		t.Errorf("Check returned session for %q/%q; want %q/%q", got.TenantID, got.UserID, fx.tenantA, fx.userA)
	}

	clock.Advance(time.Minute)
	if err := m.Logout(ctx, token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := m.Check(ctx, token); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("Check after Logout = %v; want ErrInvalidSession", err)
	}
}

func TestRevokeUserOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	userAFirst, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start user A first: %v", err)
	}
	userASecond, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start user A second: %v", err)
	}
	userBToken, err := m.Start(ctx, fx.tenantA, fx.userB)
	if err != nil {
		t.Fatalf("Start user B: %v", err)
	}
	userAOtherTenant, err := m.Start(ctx, fx.tenantB, fx.userA)
	if err != nil {
		t.Fatalf("Start user A in other tenant: %v", err)
	}

	clock.Advance(time.Minute)
	if err := m.RevokeUser(ctx, fx.tenantA, fx.userA); err != nil {
		t.Fatalf("RevokeUser: %v", err)
	}

	cases := []struct {
		name  string
		token string
		want  bool
	}{
		{"user A first", userAFirst, false},
		{"user A second", userASecond, false},
		{"user B", userBToken, true},
		{"user A in tenant B", userAOtherTenant, true},
	}
	for _, tc := range cases {
		if _, err := m.Check(ctx, tc.token); (err == nil) != tc.want {
			t.Errorf("%s: Check err = %v; want valid = %v", tc.name, err, tc.want)
		}
	}
}

func TestIdleTimeoutOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	clock.Advance(10 * time.Minute)
	if _, err := m.Check(ctx, token); err != nil {
		t.Fatalf("Check within idle window: %v", err)
	}
	clock.Advance(14 * time.Minute)
	if _, err := m.Check(ctx, token); err != nil {
		t.Fatalf("Check at 14 minutes idle: %v", err)
	}
	clock.Advance(16 * time.Minute)
	if _, err := m.Check(ctx, token); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("Check after idle timeout = %v; want ErrInvalidSession", err)
	}

	stored, err := New(fx.pool).Get(ctx, fx.tenantA, session.HashToken(token))
	if err != nil {
		t.Fatalf("Get after idle timeout: %v", err)
	}
	wantLastSeen := integrationStart.Add(24 * time.Minute)
	if !stored.LastSeenAt.Equal(wantLastSeen) {
		t.Errorf("failed Check changed LastSeenAt to %v; want %v", stored.LastSeenAt, wantLastSeen)
	}
}

func TestSwappedTenantPrefixOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	tenantID, err := session.ParseToken(token)
	if err != nil {
		t.Fatalf("ParseToken: %v", err)
	}
	if tenantID != fx.tenantA {
		t.Fatalf("token tenant = %q; want %q", tenantID, fx.tenantA)
	}
	secret := token[len(tenantID)+1:]

	swapped := fx.tenantB + "." + secret
	if _, err := m.Check(ctx, swapped); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("Check with swapped prefix = %v; want ErrInvalidSession", err)
	}
}

func TestGetUnderOtherTenantOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	id := session.HashToken(token)
	if _, err := New(fx.pool).Get(ctx, fx.tenantB, id); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("Get under tenant B = %v; want ErrInvalidSession", err)
	}
}

func TestPlainSelectWithoutTenantOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	if _, err := m.Start(ctx, fx.tenantA, fx.userA); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var count int
	err := fx.pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&count)
	if err == nil && count != 0 {
		t.Errorf("plain SELECT without app.tenant_id saw %d sessions rows; want an error or no rows", count)
	}
}

func TestDuplicateSessionIDOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	store := New(fx.pool)
	sess := session.Session{
		ID:         session.HashToken("SYNTH-duplicate-token"),
		TenantID:   fx.tenantA,
		UserID:     fx.userA,
		CreatedAt:  integrationStart,
		LastSeenAt: integrationStart,
	}
	if err := store.Create(ctx, sess); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if err := store.Create(ctx, sess); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("duplicate Create = %v; want ErrInvalidSession", err)
	}
}

func TestVerifyMFAOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)
	store := New(fx.pool)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	id := session.HashToken(token)
	before, err := store.Get(ctx, fx.tenantA, id)
	if err != nil {
		t.Fatalf("Get before VerifyMFA: %v", err)
	}
	if before.MFAVerifiedAt != nil {
		t.Errorf("fresh session MFAVerifiedAt = %v; want nil", before.MFAVerifiedAt)
	}

	clock.Advance(2 * time.Minute)
	verifiedAt := clock.now
	if err := m.VerifyMFA(ctx, token); err != nil {
		t.Fatalf("VerifyMFA: %v", err)
	}
	stored, err := store.Get(ctx, fx.tenantA, id)
	if err != nil {
		t.Fatalf("Get after VerifyMFA: %v", err)
	}
	if stored.MFAVerifiedAt == nil || !stored.MFAVerifiedAt.Equal(verifiedAt) {
		t.Errorf("stored MFAVerifiedAt = %v; want %v", stored.MFAVerifiedAt, verifiedAt)
	}

	checked, err := m.Check(ctx, token)
	if err != nil {
		t.Fatalf("Check after VerifyMFA: %v", err)
	}
	if checked.MFAVerifiedAt == nil || !checked.MFAVerifiedAt.Equal(verifiedAt) {
		t.Errorf("Check returned MFAVerifiedAt = %v; want %v", checked.MFAVerifiedAt, verifiedAt)
	}

	if err := m.VerifyMFA(ctx, token); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("second VerifyMFA = %v; want ErrInvalidSession", err)
	}
}

func TestVerifyMFAAfterLogoutOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.VerifyMFA(ctx, token); err != nil {
		t.Fatalf("VerifyMFA before Logout: %v", err)
	}

	clock.Advance(time.Minute)
	if err := m.Logout(ctx, token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if err := m.VerifyMFA(ctx, token); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("VerifyMFA after Logout = %v; want ErrInvalidSession", err)
	}
}

func TestAddMFAFailureOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupSessionsDB(ctx, t)
	clock := &fakeClock{now: integrationStart}
	m := session.NewManager(New(fx.pool), clock.Now)
	store := New(fx.pool)

	token, err := m.Start(ctx, fx.tenantA, fx.userA)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	id := session.HashToken(token)

	for want := 1; want <= 3; want++ {
		n, err := store.AddMFAFailure(ctx, fx.tenantA, id)
		if err != nil || n != want {
			t.Fatalf("AddMFAFailure count %d = %d, %v; want %d, nil", want, n, err, want)
		}
	}

	n, err := store.AddMFAFailure(ctx, fx.tenantB, id)
	if !errors.Is(err, session.ErrInvalidSession) || n != 0 {
		t.Errorf("AddMFAFailure other clinic = %d, %v; want 0, ErrInvalidSession", n, err)
	}

	clock.Advance(time.Minute)
	if err := m.Logout(ctx, token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	n, err = store.AddMFAFailure(ctx, fx.tenantA, id)
	if !errors.Is(err, session.ErrInvalidSession) || n != 0 {
		t.Errorf("AddMFAFailure revoked session = %d, %v; want 0, ErrInvalidSession", n, err)
	}
}
