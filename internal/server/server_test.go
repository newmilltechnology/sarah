package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants"
)

const (
	tenantID   = "11111111-1111-1111-1111-111111111111"
	userID     = "22222222-2222-2222-2222-222222222222"
	disabledID = "33333333-3333-3333-3333-333333333333"
	noMFAID    = "44444444-4444-4444-4444-444444444444"
	adminID    = "55555555-5555-5555-5555-555555555555"

	otherTenantID   = "66666666-6666-6666-6666-666666666666"
	otherAdminID    = "77777777-7777-7777-7777-777777777777"
	disabledAdminID = "88888888-8888-8888-8888-888888888888"

	email              = "synth.base@example.test"
	disabledEmail      = "synth.disabled@example.test"
	noMFAEmail         = "synth.nomfa@example.test"
	unknownEmail       = "synth.unknown@example.test"
	adminEmail         = "synth.admin@example.test"
	otherAdminEmail    = "synth.other.admin@example.test"
	disabledAdminEmail = "synth.disabled.admin@example.test"
)

type testClock struct {
	t time.Time
}

func (c *testClock) Now() time.Time {
	return c.t
}

func (c *testClock) Add(d time.Duration) {
	c.t = c.t.Add(d)
}

type fixture struct {
	handler    http.Handler
	users      *users.MemoryStore
	sessions   *session.MemoryStore
	auditStore audit.Store
	tenants    *tenants.MemoryStore
	clock      *testClock
	fieldKey   []byte
	secret     []byte
	password   string
	logBuf     *bytes.Buffer
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("test: random bytes")
	}
	return b
}

func newFixtureWithAudit(t *testing.T, auditStore audit.Store) *fixture {
	t.Helper()
	key := randomBytes(32)
	secret, err := totp.NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	pw := base64.RawURLEncoding.EncodeToString(randomBytes(16))
	hash, err := password.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}

	us := users.NewMemoryStore()
	ctx := context.Background()

	sealed, err := fieldcrypt.Seal(key, secret, fieldcrypt.TOTPSecretAAD(tenantID, userID))
	if err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, users.User{
		ID:            userID,
		TenantID:      tenantID,
		Email:         email,
		DisplayName:   "Synth Base",
		Role:          authz.RoleClinician,
		PasswordHash:  hash,
		TOTPSecretEnc: sealed,
		MFAEnabled:    true,
		Synthetic:     true,
	}); err != nil {
		t.Fatal(err)
	}

	disabledAt := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	sealedDisabled, err := fieldcrypt.Seal(key, secret, fieldcrypt.TOTPSecretAAD(tenantID, disabledID))
	if err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, users.User{
		ID:            disabledID,
		TenantID:      tenantID,
		Email:         disabledEmail,
		DisplayName:   "Synth Disabled",
		Role:          authz.RoleFrontDesk,
		PasswordHash:  hash,
		TOTPSecretEnc: sealedDisabled,
		MFAEnabled:    true,
		DisabledAt:    &disabledAt,
		Synthetic:     true,
	}); err != nil {
		t.Fatal(err)
	}

	if err := us.Create(ctx, users.User{
		ID:           noMFAID,
		TenantID:     tenantID,
		Email:        noMFAEmail,
		DisplayName:  "Synth No MFA",
		Role:         authz.RoleAdmin,
		PasswordHash: hash,
		MFAEnabled:   false,
		Synthetic:    true,
	}); err != nil {
		t.Fatal(err)
	}

	sealedAdmin, err := fieldcrypt.Seal(key, secret, fieldcrypt.TOTPSecretAAD(tenantID, adminID))
	if err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, users.User{
		ID:            adminID,
		TenantID:      tenantID,
		Email:         adminEmail,
		DisplayName:   "Synth Admin",
		Role:          authz.RoleAdmin,
		PasswordHash:  hash,
		TOTPSecretEnc: sealedAdmin,
		MFAEnabled:    true,
		Synthetic:     true,
	}); err != nil {
		t.Fatal(err)
	}

	sealedOtherAdmin, err := fieldcrypt.Seal(key, secret, fieldcrypt.TOTPSecretAAD(otherTenantID, otherAdminID))
	if err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, users.User{
		ID:            otherAdminID,
		TenantID:      otherTenantID,
		Email:         otherAdminEmail,
		DisplayName:   "Synth Other Admin",
		Role:          authz.RoleAdmin,
		PasswordHash:  hash,
		TOTPSecretEnc: sealedOtherAdmin,
		MFAEnabled:    true,
		Synthetic:     true,
	}); err != nil {
		t.Fatal(err)
	}

	// The seed clinics: tenantID is HIPAA covered with mfa already lowered, so
	// every lowering is refused there and raising mfa is a real change.
	// otherTenantID is not covered, so it can lower and raise freely.
	ts := tenants.NewMemoryStore()
	if err := ts.Put(ctx, switches.Tenant{
		ID:           tenantID,
		HIPAACovered: true,
		Switches:     switches.Set{MFA: switches.Lower},
	}); err != nil {
		t.Fatal(err)
	}
	if err := ts.Put(ctx, switches.Tenant{
		ID:           otherTenantID,
		HIPAACovered: false,
		Switches:     switches.Defaults(),
	}); err != nil {
		t.Fatal(err)
	}

	clock := &testClock{t: time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)}
	ss := session.NewMemoryStore()
	manager := session.NewManager(ss, clock.Now)
	writer := audit.NewWriter(auditStore)

	logBuf := &bytes.Buffer{}
	logger := slog.New(phiguard.NewAllowHandler(
		slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}),
		"action", "outcome", "code",
	))

	h := New(Deps{
		Users:    us,
		Sessions: manager,
		Audit:    writer,
		Tenants:  ts,
		FieldKey: key,
		Clock:    clock.Now,
		Log:      logger,
	})

	return &fixture{
		handler:    h,
		users:      us,
		sessions:   ss,
		auditStore: nil,
		tenants:    ts,
		clock:      clock,
		fieldKey:   key,
		secret:     secret,
		password:   pw,
		logBuf:     logBuf,
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	as := audit.NewMemoryStore()
	f := newFixtureWithAudit(t, as)
	f.auditStore = as
	return f
}

func do(h http.Handler, method, path string, body []byte, contentType, token string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, path, bytes.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func makeLoginBody(tenant, email, pw string) []byte {
	b, err := json.Marshal(map[string]string{
		"tenant_id": tenant,
		"email":     email,
		"password":  pw,
	})
	if err != nil {
		panic("test: login body")
	}
	return b
}

func makeMFABody(code string) []byte {
	b, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		panic("test: mfa body")
	}
	return b
}

func login(f *fixture, email, pw, tenant string) *httptest.ResponseRecorder {
	return do(f.handler, http.MethodPost, "/v1/login", makeLoginBody(tenant, email, pw), "application/json", "")
}

func mfa(f *fixture, token, code string) *httptest.ResponseRecorder {
	return do(f.handler, http.MethodPost, "/v1/mfa/verify", makeMFABody(code), "application/json", token)
}

func tokenFrom(rec *httptest.ResponseRecorder) string {
	var resp loginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		return ""
	}
	return resp.Token
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, want, rec.Body.String())
	}
}

func assertErrorBody(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	got := rec.Body.String()
	if got != `{"error":"`+want+`"}`+"\n" {
		t.Fatalf("error body = %q, want error %q", got, want)
	}
}

func assertNoSecrets(t *testing.T, values []string, secrets ...string) {
	t.Helper()
	for _, v := range values {
		for _, s := range secrets {
			if s != "" && strings.Contains(v, s) {
				t.Fatalf("secret %q found in %q", s, v)
			}
		}
	}
}

func eventValues(e audit.Event) []string {
	return []string{
		e.TenantID,
		e.ActorUserID,
		e.Action,
		e.ObjectType,
		e.ObjectID,
		e.Outcome,
		e.Source,
		e.PrevHash,
		e.Hash,
	}
}

func assertEventsClean(t *testing.T, events []audit.Event, secrets ...string) {
	t.Helper()
	for _, e := range events {
		assertNoSecrets(t, eventValues(e), secrets...)
	}
}

func actions(events []audit.Event) []string {
	out := make([]string, len(events))
	for i := range events {
		out[i] = events[i].Action
	}
	return out
}

func TestLoginSuccessAndMFA(t *testing.T) {
	f := newFixture(t)
	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)
	if token == "" {
		t.Fatal("login returned no token")
	}
	var resp loginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.MFARequired {
		t.Fatal("login did not require MFA")
	}

	before := do(f.handler, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, before, http.StatusUnauthorized)
	assertErrorBody(t, before, "unauthenticated")

	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	rec = mfa(f, token, code)
	assertStatus(t, rec, http.StatusNoContent)

	me := do(f.handler, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, me, http.StatusOK)
	var meResp meResponse
	if err := json.Unmarshal(me.Body.Bytes(), &meResp); err != nil {
		t.Fatal(err)
	}
	if meResp.UserID != userID || meResp.TenantID != tenantID ||
		meResp.Role != string(authz.RoleClinician) || meResp.DisplayName != "Synth Base" {
		t.Fatalf("me response = %+v", meResp)
	}

	same := mfa(f, token, code)
	assertStatus(t, same, http.StatusBadRequest)
	assertErrorBody(t, same, "invalid")

	rec2 := login(f, email, f.password, tenantID)
	assertStatus(t, rec2, http.StatusOK)
	token2 := tokenFrom(rec2)
	replay := mfa(f, token2, code)
	assertStatus(t, replay, http.StatusUnauthorized)
	assertErrorBody(t, replay, "unauthenticated")

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	gotActions := actions(events)
	wantActions := []string{"auth.login.ok", "auth.mfa.ok", "auth.login.ok", "auth.mfa.fail"}
	if len(gotActions) != len(wantActions) {
		t.Fatalf("actions = %v", gotActions)
	}
	for i := range wantActions {
		if gotActions[i] != wantActions[i] {
			t.Fatalf("actions = %v", gotActions)
		}
	}
	assertEventsClean(t, events, f.password, email, token, token2, code)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, token, token2, code)
}

func TestTOTPReplayRefusedAcrossServerRestart(t *testing.T) {
	f := newFixture(t)
	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	firstToken := tokenFrom(rec)

	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, mfa(f, firstToken, code), http.StatusNoContent)

	// A second New shares the same users and sessions stores, which models a
	// server restart: the last accepted step must still be in the store.
	restarted := New(Deps{
		Users:    f.users,
		Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit:    audit.NewWriter(f.auditStore),
		Tenants:  f.tenants,
		FieldKey: f.fieldKey,
		Clock:    f.clock.Now,
	})

	rec = do(restarted, http.MethodPost, "/v1/login", makeLoginBody(tenantID, email, f.password), "application/json", "")
	assertStatus(t, rec, http.StatusOK)
	secondToken := tokenFrom(rec)

	replay := do(restarted, http.MethodPost, "/v1/mfa/verify", makeMFABody(code), "application/json", secondToken)
	assertStatus(t, replay, http.StatusUnauthorized)
	assertErrorBody(t, replay, "unauthenticated")

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(events)
	want := []string{"auth.login.ok", "auth.mfa.ok", "auth.login.ok", "auth.mfa.fail"}
	if len(got) != len(want) {
		t.Fatalf("actions = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %v", got)
		}
	}
	assertEventsClean(t, events, f.password, email, firstToken, secondToken, code)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, firstToken, secondToken, code)
}

func TestLoginFailuresAreIdentical(t *testing.T) {
	f := newFixture(t)
	wrongPassword := "synth-wrong-not-real"
	cases := []struct {
		name   string
		email  string
		pw     string
		tenant string
	}{
		{"unknown email", unknownEmail, f.password, tenantID},
		{"wrong password", email, wrongPassword, tenantID},
		{"disabled user", disabledEmail, f.password, tenantID},
		{"user without MFA", noMFAEmail, f.password, tenantID},
		{"bad tenant id", email, f.password, "not-a-uuid"},
	}

	var first []byte
	for _, c := range cases {
		rec := login(f, c.email, c.pw, c.tenant)
		assertStatus(t, rec, http.StatusUnauthorized)
		assertErrorBody(t, rec, "unauthenticated")
		if first == nil {
			first = rec.Body.Bytes()
		} else if !bytes.Equal(first, rec.Body.Bytes()) {
			t.Fatalf("%s returned a different 401 body: %q", c.name, rec.Body.String())
		}
	}

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("audit events = %d", len(events))
	}
	for _, e := range events {
		if e.Action != "auth.login.fail" || e.Outcome != "deny" || e.Source != "server" ||
			e.ObjectType != "session" || e.ObjectID != "" {
			t.Fatalf("unexpected audit event: %+v", e)
		}
	}
	if events[0].ActorUserID != "" {
		t.Fatalf("unknown email actor = %q", events[0].ActorUserID)
	}
	if events[1].ActorUserID != userID || events[2].ActorUserID != disabledID || events[3].ActorUserID != noMFAID {
		t.Fatalf("actors = %q, %q, %q", events[1].ActorUserID, events[2].ActorUserID, events[3].ActorUserID)
	}
	assertEventsClean(t, events, f.password, email, disabledEmail, noMFAEmail, unknownEmail, wrongPassword)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, disabledEmail, noMFAEmail, unknownEmail, wrongPassword)
}

func TestLoginLimit(t *testing.T) {
	f := newFixture(t)
	wrongPassword := "synth-wrong-not-real"
	for i := 0; i < 5; i++ {
		rec := login(f, email, wrongPassword, tenantID)
		assertStatus(t, rec, http.StatusUnauthorized)
		assertErrorBody(t, rec, "unauthenticated")
	}

	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusUnauthorized)
	assertErrorBody(t, rec, "unauthenticated")

	f.clock.Add(15*time.Minute + time.Second)

	rec = login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	if tokenFrom(rec) == "" {
		t.Fatal("login after window returned no token")
	}

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(events)
	want := []string{
		"auth.login.fail", "auth.login.fail", "auth.login.fail", "auth.login.fail",
		"auth.login.fail", "auth.login.limited", "auth.login.ok",
	}
	if len(got) != len(want) {
		t.Fatalf("actions = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %v", got)
		}
	}
	assertEventsClean(t, events, f.password, email, wrongPassword)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, wrongPassword)
}

func TestMFAWrongCodesLogSessionOut(t *testing.T) {
	f := newFixture(t)
	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)

	wrong, err := totp.Generate(f.secret, f.clock.Now().Add(-10*time.Minute), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		rec = mfa(f, token, wrong)
		assertStatus(t, rec, http.StatusUnauthorized)
		assertErrorBody(t, rec, "unauthenticated")
	}

	me := do(f.handler, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, me, http.StatusUnauthorized)
	assertErrorBody(t, me, "unauthenticated")

	id := session.HashToken(token)
	var revoked bool
	for _, s := range f.sessions.Sessions() {
		if s.ID == id {
			revoked = s.RevokedAt != nil
		}
	}
	if !revoked {
		t.Fatal("session was not revoked after the fifth wrong code")
	}

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(events)
	want := []string{"auth.login.ok", "auth.mfa.fail", "auth.mfa.fail", "auth.mfa.fail", "auth.mfa.fail", "auth.mfa.fail"}
	if len(got) != len(want) {
		t.Fatalf("actions = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %v", got)
		}
	}
	assertEventsClean(t, events, f.password, email, token, wrong)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, token, wrong)
}

func TestLogoutThenMe(t *testing.T) {
	f := newFixture(t)
	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)

	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	rec = mfa(f, token, code)
	assertStatus(t, rec, http.StatusNoContent)

	rec = do(f.handler, http.MethodPost, "/v1/logout", nil, "", token)
	assertStatus(t, rec, http.StatusNoContent)

	me := do(f.handler, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, me, http.StatusUnauthorized)
	assertErrorBody(t, me, "unauthenticated")

	missing := do(f.handler, http.MethodPost, "/v1/logout", nil, "", "")
	assertStatus(t, missing, http.StatusUnauthorized)
	assertErrorBody(t, missing, "unauthenticated")

	events, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(events)
	want := []string{"auth.login.ok", "auth.mfa.ok", "auth.logout"}
	if len(got) != len(want) {
		t.Fatalf("actions = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %v", got)
		}
	}
	if events[2].ActorUserID != userID || events[2].ObjectID != session.HashToken(token) || events[2].Outcome != "allow" {
		t.Fatalf("logout event = %+v", events[2])
	}
	assertEventsClean(t, events, f.password, email, token, code)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, token, code)
}

func TestBadRequests(t *testing.T) {
	f := newFixture(t)

	unknownField := []byte(`{"tenant_id":"` + tenantID + `","email":"` + email + `","password":"` + f.password + `","extra":true}`)
	rec := do(f.handler, http.MethodPost, "/v1/login", unknownField, "application/json", "")
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	oversize := []byte(`{"tenant_id":"` + tenantID + `","email":"` + email + `","password":"` + strings.Repeat("a", 5000) + `"}`)
	rec = do(f.handler, http.MethodPost, "/v1/login", oversize, "application/json", "")
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	valid := makeLoginBody(tenantID, email, f.password)
	rec = do(f.handler, http.MethodPost, "/v1/login", valid, "text/plain", "")
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	rec = do(f.handler, http.MethodGet, "/v1/nope", nil, "", "")
	assertStatus(t, rec, http.StatusNotFound)
	assertErrorBody(t, rec, "not_found")
}

type failingAuditStore struct{}

func (s *failingAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	return audit.Event{}, false, errors.New("audit unavailable")
}

func (s *failingAuditStore) Append(ctx context.Context, e audit.Event) error {
	return errors.New("audit unavailable")
}

func (s *failingAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	return nil, errors.New("audit unavailable")
}

func TestAuditFailureOnSuccess(t *testing.T) {
	f := newFixtureWithAudit(t, &failingAuditStore{})

	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusInternalServerError)
	assertErrorBody(t, rec, "internal")

	for _, s := range f.sessions.Sessions() {
		if s.RevokedAt == nil {
			t.Fatal("session was not logged out after audit failure")
		}
	}

	rec = login(f, email, "synth-wrong-not-real", tenantID)
	assertStatus(t, rec, http.StatusUnauthorized)
	assertErrorBody(t, rec, "unauthenticated")

	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, "synth-wrong-not-real")
}

type failingStepStore struct {
	*users.MemoryStore
}

func (s *failingStepStore) AdvanceTOTPStep(ctx context.Context, tenantID, userID string, step int64) (bool, error) {
	return false, errors.New("users store unavailable")
}

func TestTOTPStepStoreErrorAnswersInternalAndLogsOut(t *testing.T) {
	f := newFixture(t)
	h := New(Deps{
		Users:    &failingStepStore{f.users},
		Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit:    audit.NewWriter(f.auditStore),
		Tenants:  f.tenants,
		FieldKey: f.fieldKey,
		Clock:    f.clock.Now,
	})

	rec := do(h, http.MethodPost, "/v1/login", makeLoginBody(tenantID, email, f.password), "application/json", "")
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)

	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	rec = do(h, http.MethodPost, "/v1/mfa/verify", makeMFABody(code), "application/json", token)
	assertStatus(t, rec, http.StatusInternalServerError)
	assertErrorBody(t, rec, "internal")

	id := session.HashToken(token)
	for _, s := range f.sessions.Sessions() {
		if s.ID == id && s.RevokedAt == nil {
			t.Fatal("session was not logged out after the users store error")
		}
	}
}

type failingMFAStore struct {
	*session.MemoryStore
}

func (s *failingMFAStore) AddMFAFailure(ctx context.Context, tenantID, id string) (int, error) {
	return 0, errors.New("sessions store unavailable")
}

func TestMFAFailureStoreErrorAnswersInternalAndLogsOut(t *testing.T) {
	f := newFixture(t)
	h := New(Deps{
		Users:    f.users,
		Sessions: session.NewManager(&failingMFAStore{f.sessions}, f.clock.Now),
		Audit:    audit.NewWriter(f.auditStore),
		Tenants:  f.tenants,
		FieldKey: f.fieldKey,
		Clock:    f.clock.Now,
	})

	rec := do(h, http.MethodPost, "/v1/login", makeLoginBody(tenantID, email, f.password), "application/json", "")
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)

	wrong, err := totp.Generate(f.secret, f.clock.Now().Add(-10*time.Minute), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	rec = do(h, http.MethodPost, "/v1/mfa/verify", makeMFABody(wrong), "application/json", token)
	assertStatus(t, rec, http.StatusInternalServerError)
	assertErrorBody(t, rec, "internal")

	id := session.HashToken(token)
	for _, s := range f.sessions.Sessions() {
		if s.ID == id && s.RevokedAt == nil {
			t.Fatal("session was not logged out after the sessions store error")
		}
	}
}

// loginVerified logs a user in, passes MFA and returns the session token.
func loginVerified(t *testing.T, f *fixture, tenant, userEmail string) string {
	t.Helper()
	rec := login(f, userEmail, f.password, tenant)
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)
	if token == "" {
		t.Fatal("login returned no token")
	}
	code, err := totp.Generate(f.secret, f.clock.Now(), 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, mfa(f, token, code), http.StatusNoContent)
	return token
}

func makeSwitchBody(t *testing.T, name, level string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]string{"switch": name, "level": level})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// assertSwitchLevels checks the body of a switches answer: the clinic's HIPAA
// flag and every one of the seven switches, each "full" or "lower".
func assertSwitchLevels(t *testing.T, body []byte, covered bool, lowered ...string) {
	t.Helper()
	var raw struct {
		HIPAACovered bool              `json:"hipaa_covered"`
		Switches     map[string]string `json:"switches"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("switches body %q: %v", string(body), err)
	}
	if raw.HIPAACovered != covered {
		t.Errorf("hipaa_covered = %v; want %v", raw.HIPAACovered, covered)
	}
	isLowered := make(map[string]bool, len(lowered))
	for _, name := range lowered {
		isLowered[name] = true
	}
	names := switches.SwitchNames()
	if len(raw.Switches) != len(names) {
		t.Fatalf("switches = %v; want exactly the %d switches", raw.Switches, len(names))
	}
	for _, name := range names {
		want := "full"
		if isLowered[name] {
			want = "lower"
		}
		got, ok := raw.Switches[name]
		if !ok {
			t.Errorf("switches has no key %q: %v", name, raw.Switches)
			continue
		}
		if got != want {
			t.Errorf("switch %q = %q; want %q", name, got, want)
		}
	}
}

func storeTenant(t *testing.T, f *fixture, tenant string) switches.Tenant {
	t.Helper()
	got, err := f.tenants.Get(context.Background(), tenant)
	if err != nil {
		t.Fatalf("tenants store: Get(%s): %v", tenant, err)
	}
	return got
}

// auditActionsInOrder returns the tenant's audit events when their actions are
// exactly want, in order.
func auditActionsInOrder(t *testing.T, f *fixture, tenant string, want ...string) []audit.Event {
	t.Helper()
	events, err := f.auditStore.All(context.Background(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(events)
	if len(got) != len(want) {
		t.Fatalf("actions = %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %v; want %v", got, want)
		}
	}
	return events
}

func assertSwitchAuditEvent(t *testing.T, e audit.Event, action, actor, tenant, outcome string) {
	t.Helper()
	if e.Action != action || e.Outcome != outcome || e.ActorUserID != actor ||
		e.ObjectType != "tenant" || e.ObjectID != tenant || e.Source != "server" {
		t.Fatalf("audit event = %+v; want %s by %s on tenant/%s with outcome %s",
			e, action, actor, tenant, outcome)
	}
}

func TestAdminGetSwitchesShowsClinicSwitches(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, tenantID, adminEmail)

	rec := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", token)
	assertStatus(t, rec, http.StatusOK)
	assertSwitchLevels(t, rec.Body.Bytes(), true, switches.SwitchMFA)

	events := auditActionsInOrder(t, f, tenantID, "auth.login.ok", "auth.mfa.ok")
	assertEventsClean(t, events, f.password, adminEmail, token)
	assertNoSecrets(t, []string{rec.Body.String(), f.logBuf.String()}, f.password, adminEmail, token)
}

func TestSwitchesClinicianIsForbiddenAndAudited(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, tenantID, email)
	before := storeTenant(t, f, tenantID)

	rec := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", token)
	assertStatus(t, rec, http.StatusForbidden)
	assertErrorBody(t, rec, "forbidden")

	rec = do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchRetention, levelLower), "application/json", token)
	assertStatus(t, rec, http.StatusForbidden)
	assertErrorBody(t, rec, "forbidden")

	events := auditActionsInOrder(t, f, tenantID,
		"auth.login.ok", "auth.mfa.ok", adminSwitchesForbiddenAction, adminSwitchesForbiddenAction)
	for _, e := range events[2:] {
		assertSwitchAuditEvent(t, e, adminSwitchesForbiddenAction, userID, tenantID, "deny")
	}

	if after := storeTenant(t, f, tenantID); after != before {
		t.Errorf("a clinician changed the clinic: %+v; want %+v", after, before)
	}
	assertEventsClean(t, events, f.password, email, token)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, email, token)
}

func TestSwitchesBeforeMFAIsUnauthenticated(t *testing.T) {
	f := newFixture(t)
	rec := login(f, email, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	token := tokenFrom(rec)

	// The session has not passed MFA, so the clinic's switches are out of
	// reach for any caller, and a caller with no session at all is refused
	// the same way.
	get := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", token)
	assertStatus(t, get, http.StatusUnauthorized)
	assertErrorBody(t, get, "unauthenticated")

	post := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchMFA, levelFull), "application/json", token)
	assertStatus(t, post, http.StatusUnauthorized)
	assertErrorBody(t, post, "unauthenticated")

	anon := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", "")
	assertStatus(t, anon, http.StatusUnauthorized)
	assertErrorBody(t, anon, "unauthenticated")
}

func TestSwitchesLowerRefusedOnCoveredClinic(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, tenantID, adminEmail)
	before := storeTenant(t, f, tenantID)

	rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchRetention, levelLower), "application/json", token)
	assertStatus(t, rec, http.StatusForbidden)
	assertErrorBody(t, rec, "forbidden")

	if after := storeTenant(t, f, tenantID); after != before {
		t.Errorf("a refused lowering saved %+v; want %+v", after, before)
	}

	events := auditActionsInOrder(t, f, tenantID,
		"auth.login.ok", "auth.mfa.ok", switches.AuditSwitchLowerRefused)
	assertSwitchAuditEvent(t, events[2], switches.AuditSwitchLowerRefused, adminID, tenantID, "deny")

	after := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", token)
	assertStatus(t, after, http.StatusOK)
	assertSwitchLevels(t, after.Body.Bytes(), true, switches.SwitchMFA)

	assertEventsClean(t, events, f.password, adminEmail, token)
	assertNoSecrets(t, []string{rec.Body.String(), f.logBuf.String()}, f.password, adminEmail, token)
}

func TestSwitchesLowerOnNonCoveredClinicSavesAndAudits(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, otherTenantID, otherAdminEmail)

	rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchRetention, levelLower), "application/json", token)
	assertStatus(t, rec, http.StatusOK)
	assertSwitchLevels(t, rec.Body.Bytes(), false, switches.SwitchRetention)

	want := switches.Set{Retention: switches.Lower}
	got := storeTenant(t, f, otherTenantID)
	if got.Switches != want {
		t.Errorf("stored switches = %+v; want %+v", got.Switches, want)
	}
	if got.HIPAACovered {
		t.Errorf("stored hipaa_covered = true; want false")
	}

	events := auditActionsInOrder(t, f, otherTenantID,
		"auth.login.ok", "auth.mfa.ok", switches.AuditSwitchLower)
	assertSwitchAuditEvent(t, events[2], switches.AuditSwitchLower, otherAdminID, otherTenantID, "allow")

	assertEventsClean(t, events, f.password, otherAdminEmail, token)
	assertNoSecrets(t, []string{rec.Body.String(), f.logBuf.String()}, f.password, otherAdminEmail, token)
}

func TestSwitchesRaiseAllowedOnCoveredClinic(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, tenantID, adminEmail)

	rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchMFA, levelFull), "application/json", token)
	assertStatus(t, rec, http.StatusOK)
	assertSwitchLevels(t, rec.Body.Bytes(), true)

	if got := storeTenant(t, f, tenantID); got.Switches != switches.Defaults() {
		t.Errorf("stored switches = %+v; want all full", got.Switches)
	}

	events := auditActionsInOrder(t, f, tenantID,
		"auth.login.ok", "auth.mfa.ok", switches.AuditSwitchRaise)
	assertSwitchAuditEvent(t, events[2], switches.AuditSwitchRaise, adminID, tenantID, "allow")

	assertEventsClean(t, events, f.password, adminEmail, token)
	assertNoSecrets(t, []string{rec.Body.String(), f.logBuf.String()}, f.password, adminEmail, token)
}

func TestSwitchesUnknownSwitchRefusedAndAudited(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, otherTenantID, otherAdminEmail)
	before := storeTenant(t, f, otherTenantID)

	names := []string{"", " ", "bogus", "MFA", "mfa ", "notifications"}
	levels := []string{levelLower, levelFull, levelLower, levelFull, levelLower, levelFull}
	for i, name := range names {
		rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
			makeSwitchBody(t, name, levels[i]), "application/json", token)
		assertStatus(t, rec, http.StatusForbidden)
		assertErrorBody(t, rec, "forbidden")
	}

	if after := storeTenant(t, f, otherTenantID); after != before {
		t.Errorf("unknown switch names changed the clinic: %+v; want %+v", after, before)
	}

	want := []string{"auth.login.ok", "auth.mfa.ok"}
	for range names {
		want = append(want, switches.AuditSwitchUnknownRefused)
	}
	events := auditActionsInOrder(t, f, otherTenantID, want...)
	for _, e := range events[2:] {
		assertSwitchAuditEvent(t, e, switches.AuditSwitchUnknownRefused, otherAdminID, otherTenantID, "deny")
	}

	assertEventsClean(t, events, f.password, otherAdminEmail, token)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, otherAdminEmail, token)
}

func TestSwitchesInvalidLevelIsBadRequest(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, otherTenantID, otherAdminEmail)
	before := storeTenant(t, f, otherTenantID)

	for _, level := range []string{"banana", "", "FULL", "Lower", "0", "highest"} {
		rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
			makeSwitchBody(t, switches.SwitchMFA, level), "application/json", token)
		assertStatus(t, rec, http.StatusBadRequest)
		assertErrorBody(t, rec, "invalid")
	}

	unknownField := []byte(`{"switch":"mfa","level":"lower","extra":true}`)
	rec := do(f.handler, http.MethodPost, "/v1/admin/switches", unknownField, "application/json", token)
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	rec = do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchMFA, levelLower), "text/plain", token)
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	oversize := []byte(`{"switch":"mfa","level":"` + strings.Repeat("a", 5000) + `"}`)
	rec = do(f.handler, http.MethodPost, "/v1/admin/switches", oversize, "application/json", token)
	assertStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec, "invalid")

	if after := storeTenant(t, f, otherTenantID); after != before {
		t.Errorf("a refused request changed the clinic: %+v; want %+v", after, before)
	}
	auditActionsInOrder(t, f, otherTenantID, "auth.login.ok", "auth.mfa.ok")

	events, err := f.auditStore.All(context.Background(), otherTenantID)
	if err != nil {
		t.Fatal(err)
	}
	assertEventsClean(t, events, f.password, otherAdminEmail, token)
	assertNoSecrets(t, []string{f.logBuf.String()}, f.password, otherAdminEmail, token)
}

func TestSwitchesDoNotCrossClinics(t *testing.T) {
	f := newFixture(t)
	adminA := loginVerified(t, f, tenantID, adminEmail)
	adminB := loginVerified(t, f, otherTenantID, otherAdminEmail)

	// Each admin sees only their own clinic.
	recA := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", adminA)
	assertStatus(t, recA, http.StatusOK)
	assertSwitchLevels(t, recA.Body.Bytes(), true, switches.SwitchMFA)

	recB := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", adminB)
	assertStatus(t, recB, http.StatusOK)
	assertSwitchLevels(t, recB.Body.Bytes(), false)

	rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchRetention, levelLower), "application/json", adminA)
	assertStatus(t, rec, http.StatusForbidden)

	rec = do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchMFA, levelLower), "application/json", adminB)
	assertStatus(t, rec, http.StatusOK)

	// Clinic A is exactly as it was: clinic B's allowed lowering, and clinic
	// A's own refused lowering, touched only their own rows.
	a := storeTenant(t, f, tenantID)
	if !a.HIPAACovered || a.Switches != (switches.Set{MFA: switches.Lower}) {
		t.Errorf("clinic A = %+v; want covered with mfa lowered only", a)
	}
	b := storeTenant(t, f, otherTenantID)
	if b.HIPAACovered || b.Switches != (switches.Set{MFA: switches.Lower}) {
		t.Errorf("clinic B = %+v; want not covered with mfa lowered only", b)
	}

	eventsA := auditActionsInOrder(t, f, tenantID,
		"auth.login.ok", "auth.mfa.ok", switches.AuditSwitchLowerRefused)
	assertSwitchAuditEvent(t, eventsA[2], switches.AuditSwitchLowerRefused, adminID, tenantID, "deny")

	eventsB := auditActionsInOrder(t, f, otherTenantID,
		"auth.login.ok", "auth.mfa.ok", switches.AuditSwitchLower)
	assertSwitchAuditEvent(t, eventsB[2], switches.AuditSwitchLower, otherAdminID, otherTenantID, "allow")

	secrets := []string{f.password, adminEmail, otherAdminEmail, adminA, adminB}
	assertEventsClean(t, eventsA, secrets...)
	assertEventsClean(t, eventsB, secrets...)
	assertNoSecrets(t, []string{f.logBuf.String()}, secrets...)
}

// flakyAuditStore appends the first failAfter events and refuses every event
// after them, so a test can put the audit chain down right after a save.
type flakyAuditStore struct {
	inner     audit.Store
	failAfter int
	appended  int
}

func (s *flakyAuditStore) Last(ctx context.Context, tenant string) (audit.Event, bool, error) {
	return s.inner.Last(ctx, tenant)
}

func (s *flakyAuditStore) Append(ctx context.Context, e audit.Event) error {
	s.appended++
	if s.appended > s.failAfter {
		return errors.New("audit chain is down")
	}
	return s.inner.Append(ctx, e)
}

func (s *flakyAuditStore) All(ctx context.Context, tenant string) ([]audit.Event, error) {
	return s.inner.All(ctx, tenant)
}

func TestSwitchesAuditFailureAfterSaveKeepsChange(t *testing.T) {
	inner := audit.NewMemoryStore()
	f := newFixtureWithAudit(t, &flakyAuditStore{inner: inner, failAfter: 2})
	f.auditStore = inner

	token := loginVerified(t, f, otherTenantID, otherAdminEmail)

	rec := do(f.handler, http.MethodPost, "/v1/admin/switches",
		makeSwitchBody(t, switches.SwitchRetention, levelLower), "application/json", token)
	assertStatus(t, rec, http.StatusInternalServerError)
	assertErrorBody(t, rec, "internal")

	// The audit chain was down, so the allow event never landed, and the
	// saved switch change stays saved: see the comment in handleSwitchesPost.
	auditActionsInOrder(t, f, otherTenantID, "auth.login.ok", "auth.mfa.ok")
	got := storeTenant(t, f, otherTenantID)
	if got.Switches != (switches.Set{Retention: switches.Lower}) {
		t.Errorf("stored switches = %+v; want the saved lowering", got.Switches)
	}

	after := do(f.handler, http.MethodGet, "/v1/admin/switches", nil, "", token)
	assertStatus(t, after, http.StatusOK)
	assertSwitchLevels(t, after.Body.Bytes(), false, switches.SwitchRetention)

	assertNoSecrets(t, []string{rec.Body.String(), f.logBuf.String()},
		f.password, otherAdminEmail, token)
}

// TestMeCarriesWords: /v1/me carries the build's customer words (the func
// serverwire sets when the customers module is in the build), and an
// empty object - never null - when the build has none.
func TestMeCarriesWords(t *testing.T) {
	f := newFixture(t)
	token := loginVerified(t, f, tenantID, email)

	rec := do(f.handler, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"words":{}`) {
		t.Fatalf("body without the words func = %s", rec.Body.String())
	}
	var bare meResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bare); err != nil || len(bare.Words) != 0 {
		t.Fatalf("words = %+v, %v; want an empty object", bare.Words, err)
	}

	wordsServer := New(Deps{
		Users:    f.users,
		Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit:    audit.NewWriter(f.auditStore),
		Tenants:  f.tenants,
		FieldKey: f.fieldKey,
		Clock:    f.clock.Now,
		CustomerWords: func(ctx context.Context, tenantID string) map[string]string {
			return map[string]string{"one": "SYNTH one", "many": "SYNTH many", "former": "SYNTH former", "inactive": "SYNTH inactive"}
		},
	})
	rec = do(wordsServer, http.MethodGet, "/v1/me", nil, "", token)
	assertStatus(t, rec, http.StatusOK)
	var me meResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"one": "SYNTH one", "many": "SYNTH many", "former": "SYNTH former", "inactive": "SYNTH inactive"} {
		if me.Words[k] != want {
			t.Fatalf("words = %v; want %q under %q", me.Words, want, k)
		}
	}
}
