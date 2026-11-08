package acceptance

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/server"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

// testClock is the clock handed to the server and the session manager, so a
// test can move time on and watch the login window close.
type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// fixture is one synthetic clinic, its synthetic admin user and the TLS
// server serving the real stores over the test database.
type fixture struct {
	pool     *pgxpool.Pool
	srv      *httptest.Server
	clock    *testClock
	tenantID string
	userID   string
	email    string
	password string
	secret   []byte
}

type loginBody struct {
	TenantID string `json:"tenant_id"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type mfaBody struct {
	Code string `json:"code"`
}

type loginReply struct {
	Token       string `json:"token"`
	MFARequired bool   `json:"mfa_required"`
}

type meReply struct {
	UserID      string `json:"user_id"`
	TenantID    string `json:"tenant_id"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

func testPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping the PostgreSQL acceptance test")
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

// lockTestDB holds the shared integration-test advisory lock on one
// connection for the whole test, so no other test resets the schema under it.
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

// requireRoles skips when the roles the core migrations grant to are not in
// the cluster the DSN points at.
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
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running acceptance tests")
	}
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate random bytes: %v", err)
	}
	return b
}

// newTestUUID returns a fresh lower-case canonical uuid, the shape every
// tenant, user and audit id must have.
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

// setup resets the test schema, migrates the core migrations onto it, inserts
// one synthetic clinic and one synthetic admin user through pgusers, and
// serves the real server over the real stores on a TLS test server.
func setup(t *testing.T) *fixture {
	t.Helper()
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

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	switchesJSON, err := json.Marshal(switches.Defaults())
	if err != nil {
		t.Fatalf("encode the default switches: %v", err)
	}
	tenantID := newTestUUID(t)
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic)
		 VALUES ($1, $2, true, $3, true)`,
		tenantID, "SYNTH Clinic Acceptance", string(switchesJSON)); err != nil {
		t.Fatalf("insert synthetic clinic: %v", err)
	}

	userID := newTestUUID(t)
	fieldKey := randomBytes(t, 32)
	secret, err := totp.NewSecret()
	if err != nil {
		t.Fatalf("totp.NewSecret: %v", err)
	}
	sealed, err := fieldcrypt.Seal(fieldKey, secret, fieldcrypt.TOTPSecretAAD(tenantID, userID))
	if err != nil {
		t.Fatalf("fieldcrypt.Seal: %v", err)
	}
	pw := base64.RawURLEncoding.EncodeToString(randomBytes(t, 24))
	hash, err := password.Hash(pw)
	if err != nil {
		t.Fatalf("password.Hash: %v", err)
	}
	email := "synth-admin-" + newTestUUID(t) + "@example.invalid"

	// pgusers.Create runs inside tenancy.WithTenant, so the insert happens
	// inside the clinic's own row level security lock.
	if err := pgusers.New(pool).Create(ctx, users.User{
		ID:            userID,
		TenantID:      tenantID,
		Email:         email,
		DisplayName:   "SYNTH Clinic Admin",
		Role:          authz.RoleAdmin,
		PasswordHash:  hash,
		TOTPSecretEnc: sealed,
		MFAEnabled:    true,
		Synthetic:     true,
	}); err != nil {
		t.Fatalf("create synthetic admin user: %v", err)
	}

	clock := &testClock{at: time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)}
	srv := httptest.NewTLSServer(server.New(server.Deps{
		Users:    pgusers.New(pool),
		Sessions: session.NewManager(pgsession.New(pool), clock.Now),
		Audit:    audit.NewWriter(pgstore.New(pool)),
		FieldKey: fieldKey,
		Clock:    clock.Now,
	}))
	t.Cleanup(srv.Close)

	return &fixture{
		pool:     pool,
		srv:      srv,
		clock:    clock,
		tenantID: tenantID,
		userID:   userID,
		email:    email,
		password: pw,
		secret:   secret,
	}
}

// call sends one request over the test server's own client and returns its
// status and body. It never prints a body: a login response carries a token.
func (f *fixture) call(t *testing.T, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode the %s %s request body: %v", method, path, err)
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, f.srv.URL+path, payload)
	if err != nil {
		t.Fatalf("build %s %s request: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s failed", method, path)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the %s %s response body: %v", method, path, err)
	}
	return resp.StatusCode, out
}

func (f *fixture) login(t *testing.T, email, pw string) (int, []byte) {
	t.Helper()
	return f.call(t, http.MethodPost, "/v1/login", "", loginBody{TenantID: f.tenantID, Email: email, Password: pw})
}

func (f *fixture) loginToken(t *testing.T, pw string) string {
	t.Helper()
	status, body := f.login(t, f.email, pw)
	if status != http.StatusOK {
		t.Fatalf("login with the right password = %d; want 200", status)
	}
	var reply loginReply
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal("login response is not JSON")
	}
	if reply.Token == "" {
		t.Fatal("login returned no token")
	}
	return reply.Token
}

func (f *fixture) mfaVerify(t *testing.T, token, code string) int {
	t.Helper()
	status, _ := f.call(t, http.MethodPost, "/v1/mfa/verify", token, mfaBody{Code: code})
	return status
}

func (f *fixture) me(t *testing.T, token string) (int, []byte) {
	t.Helper()
	return f.call(t, http.MethodGet, "/v1/me", token, nil)
}

func (f *fixture) logout(t *testing.T, token string) int {
	t.Helper()
	status, _ := f.call(t, http.MethodPost, "/v1/logout", token, nil)
	return status
}

func (f *fixture) otpCode(t *testing.T) string {
	t.Helper()
	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatalf("totp.Generate: %v", err)
	}
	return code
}

// TestCoreAuthWalkOverPostgres walks the login, MFA, me and logout endpoints
// against the real server over the real PostgreSQL stores, then checks the
// clinic's audit chain.
func TestCoreAuthWalkOverPostgres(t *testing.T) {
	ctx := context.Background()
	f := setup(t)

	// A wrong password is refused, and it is the chain's auth.login.fail.
	if status, _ := f.login(t, f.email, "SYNTH-wrong-password"); status != http.StatusUnauthorized {
		t.Fatalf("login with a wrong password = %d; want 401", status)
	}

	status, body := f.login(t, f.email, f.password)
	if status != http.StatusOK {
		t.Fatalf("login with the right password = %d; want 200", status)
	}
	var first loginReply
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatal("login response is not JSON")
	}
	if first.Token == "" {
		t.Fatal("login with the right password returned no token")
	}
	if !first.MFARequired {
		t.Error("login response mfa_required = false; want true")
	}

	if status, _ = f.me(t, first.Token); status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me before MFA = %d; want 401", status)
	}

	otp := f.otpCode(t)
	if status = f.mfaVerify(t, first.Token, otp); status != http.StatusNoContent {
		t.Fatalf("POST /v1/mfa/verify = %d; want 204", status)
	}

	status, body = f.me(t, first.Token)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/me after MFA = %d; want 200", status)
	}
	var me meReply
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatal("GET /v1/me response is not JSON")
	}
	if me.UserID != f.userID {
		t.Errorf("GET /v1/me user_id = %q; want the admin's id", me.UserID)
	}
	if me.TenantID != f.tenantID {
		t.Errorf("GET /v1/me tenant_id = %q; want the clinic's id", me.TenantID)
	}
	if me.Role != string(authz.RoleAdmin) {
		t.Errorf("GET /v1/me role = %q; want %q", me.Role, string(authz.RoleAdmin))
	}
	if me.DisplayName != "SYNTH Clinic Admin" {
		t.Errorf("GET /v1/me display_name = %q; want %q", me.DisplayName, "SYNTH Clinic Admin")
	}

	// A second login gets its own session, and that session refuses the
	// code the first one already used.
	secondToken := f.loginToken(t, f.password)
	if secondToken == first.Token {
		t.Fatal("the second login reused the first session token")
	}
	if status = f.mfaVerify(t, secondToken, otp); status != http.StatusUnauthorized {
		t.Fatalf("POST /v1/mfa/verify with an already-used code = %d; want 401", status)
	}
	if status, _ = f.me(t, secondToken); status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me on the refused session = %d; want 401", status)
	}

	if status = f.logout(t, first.Token); status != http.StatusNoContent {
		t.Fatalf("POST /v1/logout = %d; want 204", status)
	}
	if status, _ = f.me(t, first.Token); status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me after logout = %d; want 401", status)
	}

	events, err := pgstore.New(f.pool).All(ctx, f.tenantID)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("the clinic's audit chain is empty after the walk")
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("the clinic's audit chain does not verify; first bad event %d", firstBad)
	}

	actions := make(map[string]int, len(events))
	for _, e := range events {
		actions[e.Action]++
	}
	for _, want := range []string{"auth.login.ok", "auth.mfa.ok", "auth.logout", "auth.login.fail"} {
		if actions[want] == 0 {
			t.Errorf("the audit chain holds no %q event", want)
		}
	}

	assertNoSecrets(t, events, f.email, f.password, otp, first.Token, secondToken)
}

// TestLoginLockoutWindowOverPostgres checks that five wrong passwords lock
// the account out for the window, and that the right password works again
// once the clock has moved the window on.
func TestLoginLockoutWindowOverPostgres(t *testing.T) {
	f := setup(t)

	for i := 1; i <= 5; i++ {
		if status, _ := f.login(t, f.email, "SYNTH-wrong-password"); status != http.StatusUnauthorized {
			t.Fatalf("wrong password attempt %d = %d; want 401", i, status)
		}
	}
	if status, _ := f.login(t, f.email, f.password); status != http.StatusUnauthorized {
		t.Fatalf("the right password right after five failures = %d; want 401 while the window is open", status)
	}

	f.clock.Add(15 * time.Minute)

	token := f.loginToken(t, f.password)
	if token == "" {
		t.Fatal("login after the window closed returned no token")
	}
	if status, _ := f.me(t, token); status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me on the new session before MFA = %d; want 401", status)
	}
}

// TestUnknownAndRealEmailRefusedIdenticallyOverPostgres checks that a wrong
// password for an email that exists and one that does not are refused the
// same way, so the reply never says which emails the clinic has.
func TestUnknownAndRealEmailRefusedIdenticallyOverPostgres(t *testing.T) {
	f := setup(t)

	unknown := "synth-nobody-" + newTestUUID(t) + "@example.invalid"
	unknownStatus, unknownBody := f.login(t, unknown, "SYNTH-wrong-password")
	realStatus, realBody := f.login(t, f.email, "SYNTH-wrong-password")

	if unknownStatus != http.StatusUnauthorized || realStatus != http.StatusUnauthorized {
		t.Fatalf("unknown email = %d and real email = %d; want 401 and 401", unknownStatus, realStatus)
	}
	if !bytes.Equal(unknownBody, realBody) {
		t.Errorf("the two refusals are not byte-identical: %d bytes and %d bytes", len(unknownBody), len(realBody))
	}
}

// assertNoSecrets reports any audit event field that carries one of the
// test's secrets. It never prints a field value or a secret.
func assertNoSecrets(t *testing.T, events []audit.Event, secrets ...string) {
	t.Helper()
	for i, e := range events {
		fields := map[string]string{
			"tenant_id":     e.TenantID,
			"actor_user_id": e.ActorUserID,
			"action":        e.Action,
			"object_type":   e.ObjectType,
			"object_id":     e.ObjectID,
			"outcome":       e.Outcome,
			"source":        e.Source,
			"at":            e.At.UTC().Format(time.RFC3339Nano),
			"prev_hash":     e.PrevHash,
			"hash":          e.Hash,
		}
		for name, value := range fields {
			for _, secret := range secrets {
				if secret == "" {
					continue
				}
				if strings.Contains(value, secret) {
					t.Errorf("audit event %d field %q carries test secret material", i, name)
				}
			}
		}
	}
}
