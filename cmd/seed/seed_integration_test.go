package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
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

func TestSeedAgainstPostgres(t *testing.T) {
	ctx := context.Background()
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

	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	fieldKey := make([]byte, 32)
	if _, err := rand.Read(fieldKey); err != nil {
		t.Fatalf("generate field key: %v", err)
	}

	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	outPath := filepath.Join(dir, "seed-credentials.txt")
	envText := "NEWMILL_OWNER_DB_DSN=" + dsn + "\n" +
		"NEWMILL_DB_DSN=" + dsn + "\n" +
		"NEWMILL_FIELD_KEY=" + base64.StdEncoding.EncodeToString(fieldKey) + "\n"
	if err := os.WriteFile(envPath, []byte(envText), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	var printed bytes.Buffer
	if err := run(ctx, envPath, outPath, &printed, &pgseed{}); err != nil {
		t.Fatalf("run seed: %v (printed: %s)", err, printed.String())
	}
	if printed.String() != "seeded; login written to "+outPath+"\n" {
		t.Errorf("output = %q; want exactly the final line", printed.String())
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read credentials file: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("credentials file has %d lines, want 5", len(lines))
	}
	tenantID := lines[0]

	var (
		name    string
		covered bool
		swText  string
		synth   bool
	)
	if err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT name, hipaa_covered, switches::text, synthetic FROM tenants WHERE id = $1`,
			tenantID).Scan(&name, &covered, &swText, &synth)
	}); err != nil {
		t.Fatalf("read tenant: %v", err)
	}
	if name != clinicName || !covered || !synth {
		t.Error("tenant row does not hold the synthetic HIPAA clinic")
	}
	var set switches.Set
	if err := json.Unmarshal([]byte(swText), &set); err != nil {
		t.Fatalf("decode tenant switches: %v", err)
	}
	if set != switches.Defaults() {
		t.Error("tenant switches are not switches.Defaults()")
	}

	var (
		userID      string
		email       string
		displayName string
		role        string
		hash        string
		secretEnc   []byte
		mfaEnabled  bool
		userSynth   bool
	)
	if err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id::text, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, synthetic
			 FROM users WHERE tenant_id = $1 AND email = $2`,
			tenantID, adminEmail).Scan(&userID, &email, &displayName, &role, &hash, &secretEnc, &mfaEnabled, &userSynth)
	}); err != nil {
		t.Fatalf("read admin user: %v", err)
	}
	if email != adminEmail || displayName != adminDisplayName || role != "admin" || !mfaEnabled || !userSynth {
		t.Error("user row does not hold the synthetic admin login")
	}

	ok, err := password.Verify(lines[2], hash)
	if err != nil {
		t.Fatalf("verify stored password hash: %v", err)
	}
	if !ok {
		t.Error("stored password hash does not verify the written password")
	}

	secretBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(lines[3])
	if err != nil {
		t.Fatalf("decode written TOTP secret: %v", err)
	}
	opened, err := fieldcrypt.Open(fieldKey, secretEnc, fieldcrypt.TOTPSecretAAD(tenantID, userID))
	if err != nil {
		t.Fatalf("open stored TOTP secret: %v", err)
	}
	if !bytes.Equal(opened, secretBytes) {
		t.Error("stored TOTP secret does not match the written secret")
	}
}
