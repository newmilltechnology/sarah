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
)

const (
	tenantID   = "11111111-1111-1111-1111-111111111111"
	userID     = "22222222-2222-2222-2222-222222222222"
	disabledID = "33333333-3333-3333-3333-333333333333"
	noMFAID    = "44444444-4444-4444-4444-444444444444"

	email         = "synth.base@example.test"
	disabledEmail = "synth.disabled@example.test"
	noMFAEmail    = "synth.nomfa@example.test"
	unknownEmail  = "synth.unknown@example.test"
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
	auditStore *audit.MemoryStore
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
		FieldKey: key,
		Clock:    clock.Now,
		Log:      logger,
	})

	return &fixture{
		handler:    h,
		users:      us,
		sessions:   ss,
		auditStore: nil,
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
