package pgusers

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

type testFixture struct {
	pool    *pgxpool.Pool
	tenantA string
	tenantB string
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

func insertSyntheticTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, name string) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenantID, name)
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
}

func setupUsersDB(ctx context.Context, t *testing.T) testFixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)

	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() {
		if err := testdb.Reset(context.WithoutCancel(ctx), pool); err != nil {
			t.Errorf("reset test database: %v", err)
		}
	})

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	fx := testFixture{pool: pool}
	fx.tenantA = newTestUUID(t)
	fx.tenantB = newTestUUID(t)
	insertSyntheticTenant(ctx, t, pool, fx.tenantA, "SYNTH-tenant-a")
	insertSyntheticTenant(ctx, t, pool, fx.tenantB, "SYNTH-tenant-b")
	return fx
}

func syntheticUser(tenantID, id, email string) users.User {
	return users.User{
		ID:           id,
		TenantID:     tenantID,
		Email:        email,
		DisplayName:  "SYNTH User",
		Role:         authz.RoleClinician,
		PasswordHash: "SYNTH-not-a-real-password-hash",
		MFAEnabled:   false,
		Synthetic:    true,
	}
}

func TestCreateFindByEmailAndGetOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	store := New(fx.pool)
	id := newTestUUID(t)

	u := syntheticUser(fx.tenantA, id, "SYNTH-user-a@example.invalid")
	if err := store.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}

	found, err := store.FindByEmail(ctx, fx.tenantA, "  SYNTH-USER-A@EXAMPLE.INVALID  ")
	if err != nil {
		t.Fatalf("FindByEmail with different case and spaces: %v", err)
	}
	if found.ID != id || found.TenantID != fx.tenantA {
		t.Errorf("FindByEmail returned %q/%q; want %q/%q", found.ID, found.TenantID, id, fx.tenantA)
	}
	if found.Email != "synth-user-a@example.invalid" {
		t.Errorf("FindByEmail email = %q; want normalized %q", found.Email, "synth-user-a@example.invalid")
	}

	got, err := store.Get(ctx, fx.tenantA, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != id || got.Email != found.Email {
		t.Errorf("Get returned %q/%q; want %q/%q", got.ID, got.Email, id, found.Email)
	}
}

func TestSameEmailSeparateByTenantOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	store := New(fx.pool)
	email := "SYNTH-shared@example.invalid"
	idA := newTestUUID(t)
	idB := newTestUUID(t)

	if err := store.Create(ctx, syntheticUser(fx.tenantA, idA, email)); err != nil {
		t.Fatalf("Create tenant A: %v", err)
	}
	if err := store.Create(ctx, syntheticUser(fx.tenantB, idB, email)); err != nil {
		t.Fatalf("Create tenant B: %v", err)
	}

	gotA, err := store.FindByEmail(ctx, fx.tenantA, " SYNTH-SHARED@EXAMPLE.INVALID ")
	if err != nil {
		t.Fatalf("FindByEmail tenant A: %v", err)
	}
	if gotA.ID != idA || gotA.TenantID != fx.tenantA {
		t.Errorf("tenant A FindByEmail returned %q/%q; want %q/%q", gotA.ID, gotA.TenantID, idA, fx.tenantA)
	}

	gotB, err := store.FindByEmail(ctx, fx.tenantB, email)
	if err != nil {
		t.Fatalf("FindByEmail tenant B: %v", err)
	}
	if gotB.ID != idB || gotB.TenantID != fx.tenantB {
		t.Errorf("tenant B FindByEmail returned %q/%q; want %q/%q", gotB.ID, gotB.TenantID, idB, fx.tenantB)
	}
}

func TestWrongTenantAndDuplicateEmailOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	store := New(fx.pool)
	id := newTestUUID(t)
	email := "SYNTH-user-a@example.invalid"

	if err := store.Create(ctx, syntheticUser(fx.tenantA, id, email)); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := store.FindByEmail(ctx, fx.tenantB, email); !errors.Is(err, users.ErrNotFound) {
		t.Errorf("FindByEmail under tenant B = %v; want ErrNotFound", err)
	}
	if _, err := store.Get(ctx, fx.tenantB, id); !errors.Is(err, users.ErrNotFound) {
		t.Errorf("Get under tenant B = %v; want ErrNotFound", err)
	}

	duplicate := syntheticUser(fx.tenantA, newTestUUID(t), "  SYNTH-USER-A@EXAMPLE.INVALID  ")
	if err := store.Create(ctx, duplicate); !errors.Is(err, users.ErrDuplicateEmail) {
		t.Errorf("duplicate Create = %v; want ErrDuplicateEmail", err)
	}
}

func TestDisabledAndTOTPOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	store := New(fx.pool)
	id := newTestUUID(t)

	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("generate TOTP secret bytes: %v", err)
	}
	disabledAt := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)

	u := syntheticUser(fx.tenantA, id, "SYNTH-disabled@example.invalid")
	u.TOTPSecretEnc = secret
	u.MFAEnabled = true
	u.DisabledAt = &disabledAt
	if err := store.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := store.Get(ctx, fx.tenantA, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.DisabledAt == nil {
		t.Errorf("Get DisabledAt is nil; want it set")
	} else if !got.DisabledAt.Equal(disabledAt) {
		t.Errorf("Get DisabledAt = %v; want %v", got.DisabledAt, disabledAt)
	}
	if !bytes.Equal(got.TOTPSecretEnc, secret) {
		t.Errorf("Get TOTPSecretEnc did not round trip")
	}

	found, err := store.FindByEmail(ctx, fx.tenantA, " SYNTH-DISABLED@EXAMPLE.INVALID ")
	if err != nil {
		t.Fatalf("FindByEmail: %v", err)
	}
	if found.DisabledAt == nil || !found.DisabledAt.Equal(disabledAt) {
		t.Errorf("FindByEmail DisabledAt = %v; want %v", found.DisabledAt, disabledAt)
	}
	if !bytes.Equal(found.TOTPSecretEnc, secret) {
		t.Errorf("FindByEmail TOTPSecretEnc did not round trip")
	}
}

func TestAdvanceTOTPStepOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	store := New(fx.pool)
	id := newTestUUID(t)

	if err := store.Create(ctx, syntheticUser(fx.tenantA, id, "SYNTH-user-step@example.invalid")); err != nil {
		t.Fatalf("Create: %v", err)
	}

	advanced, err := store.AdvanceTOTPStep(ctx, fx.tenantA, id, 10)
	if err != nil || !advanced {
		t.Fatalf("AdvanceTOTPStep higher = %v, %v; want true, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, fx.tenantA, id, 10)
	if err != nil || advanced {
		t.Errorf("AdvanceTOTPStep equal = %v, %v; want false, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, fx.tenantA, id, 9)
	if err != nil || advanced {
		t.Errorf("AdvanceTOTPStep lower = %v, %v; want false, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, fx.tenantA, id, 11)
	if err != nil || !advanced {
		t.Errorf("AdvanceTOTPStep next higher = %v, %v; want true, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, fx.tenantB, id, 12)
	if advanced || !errors.Is(err, users.ErrNotFound) {
		t.Errorf("AdvanceTOTPStep wrong clinic = %v, %v; want false, ErrNotFound", advanced, err)
	}

	unknown := newTestUUID(t)
	advanced, err = store.AdvanceTOTPStep(ctx, fx.tenantA, unknown, 12)
	if advanced || !errors.Is(err, users.ErrNotFound) {
		t.Errorf("AdvanceTOTPStep unknown user = %v, %v; want false, ErrNotFound", advanced, err)
	}
}
