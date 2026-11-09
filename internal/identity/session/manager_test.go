package session

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

var testStart = time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)

var testCtx = context.Background()

const (
	tenantA = "1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"
	tenantB = "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d"
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func newTestManager(c *fakeClock) *Manager {
	return NewManager(NewMemoryStore(), c.Now)
}

func TestStartIssuesTokenAndStoresOnlyHash(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	tenantID, err := ParseToken(token)
	if err != nil {
		t.Fatalf("token does not parse: %v", err)
	}
	if tenantID != tenantA {
		t.Errorf("token tenant prefix = %q, want %q", tenantID, tenantA)
	}
	if strings.Count(token, ".") != 1 {
		t.Errorf("token has %d dots, want 1", strings.Count(token, "."))
	}
	secret := token[len(tenantID)+1:]
	if len(secret) != base64.RawURLEncoding.EncodedLen(TokenBytes) {
		t.Errorf("token secret has %d characters, want %d", len(secret), base64.RawURLEncoding.EncodedLen(TokenBytes))
	}
	decoded, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("token secret is not base64url: %v", err)
	}
	if len(decoded) != TokenBytes {
		t.Fatalf("token decodes to %d bytes, want %d", len(decoded), TokenBytes)
	}
	if strings.ContainsAny(secret, "+/=") {
		t.Errorf("token secret is padded or not base64url: %q", secret)
	}

	other, err := m.Start(testCtx, tenantA, "SYNTH-user-2")
	if err != nil {
		t.Fatalf("second Start returned error: %v", err)
	}
	if other == token {
		t.Fatal("two Start calls returned the same token")
	}

	sessions := m.Store.(*MemoryStore).Sessions()
	if len(sessions) != 2 {
		t.Fatalf("store holds %d sessions, want 2", len(sessions))
	}
	first := sessions[0]
	if first.ID != HashToken(token) && first.ID != HashToken(other) {
		t.Errorf("session ID %q is not the hash of an issued token", first.ID)
	}
	if !first.CreatedAt.Equal(testStart) || !first.LastSeenAt.Equal(testStart) {
		t.Errorf("fresh session timestamps = %v/%v, want %v", first.CreatedAt, first.LastSeenAt, testStart)
	}
	if first.RevokedAt != nil {
		t.Errorf("fresh session has RevokedAt set")
	}
}

func TestCheckReturnsSessionAndTouchesLastSeen(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(5 * time.Minute)
	got, err := m.Check(testCtx, token)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if got.TenantID != tenantA || got.UserID != "SYNTH-user-1" {
		t.Errorf("Check returned session for %s/%s", got.TenantID, got.UserID)
	}
	if !got.LastSeenAt.Equal(testStart.Add(5 * time.Minute)) {
		t.Errorf("Check returned LastSeenAt %v, want %v", got.LastSeenAt, testStart.Add(5*time.Minute))
	}

	stored, err := m.Store.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	if !stored.LastSeenAt.Equal(testStart.Add(5 * time.Minute)) {
		t.Errorf("stored LastSeenAt %v, want %v", stored.LastSeenAt, testStart.Add(5*time.Minute))
	}
	if !stored.CreatedAt.Equal(testStart) {
		t.Errorf("stored CreatedAt %v, want %v", stored.CreatedAt, testStart)
	}
}

func TestIdleTimeoutExpiresSession(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(10 * time.Minute)
	if _, err := m.Check(testCtx, token); err != nil {
		t.Fatalf("Check within idle window failed: %v", err)
	}

	c.Advance(14 * time.Minute)
	if _, err := m.Check(testCtx, token); err != nil {
		t.Fatalf("Check at 14 minutes idle failed: %v", err)
	}

	c.Advance(16 * time.Minute)
	if _, err := m.Check(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("Check after idle timeout: got err %v, want ErrInvalidSession", err)
	}

	stored, err := m.Store.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	if !stored.LastSeenAt.Equal(testStart.Add(24 * time.Minute)) {
		t.Errorf("failed Check changed LastSeenAt to %v, want %v", stored.LastSeenAt, testStart.Add(24*time.Minute))
	}
}

func TestAbsoluteLifetimeExpiresDespiteConstantActivity(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	for elapsed := time.Duration(0); elapsed < m.AbsoluteLifetime; elapsed += 10 * time.Minute {
		c.Advance(10 * time.Minute)
		if _, err := m.Check(testCtx, token); err != nil {
			t.Fatalf("Check at %v after start failed: %v", c.now.Sub(testStart), err)
		}
	}

	c.Advance(10 * time.Minute)
	if _, err := m.Check(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("Check at %v after start with constant activity: got err %v, want ErrInvalidSession", c.now.Sub(testStart), err)
	}
}

func TestLogoutEndsSession(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(time.Minute)
	if err := m.Logout(testCtx, token); err != nil {
		t.Fatalf("Logout returned error: %v", err)
	}
	if _, err := m.Check(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("Check after Logout: got err %v, want ErrInvalidSession", err)
	}
	if err := m.Logout(testCtx, token); err != nil {
		t.Fatalf("repeated Logout returned error: %v", err)
	}
	if err := m.Logout(testCtx, "SYNTH-unknown-token"); err != nil {
		t.Fatalf("Logout of unknown token returned error: %v", err)
	}

	stored, err := m.Store.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	if stored.RevokedAt == nil || !stored.RevokedAt.Equal(testStart.Add(time.Minute)) {
		t.Errorf("RevokedAt = %v, want %v", stored.RevokedAt, testStart.Add(time.Minute))
	}
}

func TestRevokeUserEndsOnlyThatUsersSessions(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	userOneT1a, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	userOneT1b, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	userTwoT1, err := m.Start(testCtx, tenantA, "SYNTH-user-2")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	userOneT2, err := m.Start(testCtx, tenantB, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(time.Minute)
	if err := m.RevokeUser(testCtx, tenantA, "SYNTH-user-1"); err != nil {
		t.Fatalf("RevokeUser returned error: %v", err)
	}

	cases := []struct {
		name  string
		token string
		want  bool
	}{
		{"revoked user first session", userOneT1a, false},
		{"revoked user second session", userOneT1b, false},
		{"other user same tenant", userTwoT1, true},
		{"same user other tenant", userOneT2, true},
	}
	for _, tc := range cases {
		if _, err := m.Check(testCtx, tc.token); (err == nil) != tc.want {
			t.Errorf("%s: Check err = %v, want valid = %v", tc.name, err, tc.want)
		}
	}

	for _, s := range m.Store.(*MemoryStore).Sessions() {
		revoked := s.RevokedAt != nil
		want := s.TenantID == tenantA && s.UserID == "SYNTH-user-1"
		if revoked != want {
			t.Errorf("session for %s/%s: RevokedAt set = %v, want %v", s.TenantID, s.UserID, revoked, want)
		}
	}
}

func TestAllFailuresReturnSameError(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	revoked, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if err := m.Logout(testCtx, revoked); err != nil {
		t.Fatalf("Logout returned error: %v", err)
	}

	idleExpired, err := m.Start(testCtx, tenantA, "SYNTH-user-2")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	lifetimeExpired, err := m.Start(testCtx, tenantA, "SYNTH-user-3")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(13 * time.Hour)

	cases := []struct {
		name  string
		token string
	}{
		{"unknown token", "SYNTH-unknown-token"},
		{"logged out token", revoked},
		{"idle expired token", idleExpired},
		{"lifetime expired token", lifetimeExpired},
	}
	for _, tc := range cases {
		if _, err := m.Check(testCtx, tc.token); err != ErrInvalidSession {
			t.Errorf("%s: Check err = %v, want exactly ErrInvalidSession", tc.name, err)
		}
	}
}

func TestNewSessionHasNilMFAVerifiedAt(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	stored, err := m.Store.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	if stored.MFAVerifiedAt != nil {
		t.Errorf("fresh session MFAVerifiedAt = %v, want nil", stored.MFAVerifiedAt)
	}
	checked, err := m.Check(testCtx, token)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if checked.MFAVerifiedAt != nil {
		t.Errorf("fresh Check returned MFAVerifiedAt = %v, want nil", checked.MFAVerifiedAt)
	}
}

func TestVerifyMFASetsNowAndCheckReturnsIt(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}

	c.Advance(5 * time.Minute)
	verifiedAt := c.now
	if err := m.VerifyMFA(testCtx, token); err != nil {
		t.Fatalf("VerifyMFA returned error: %v", err)
	}

	stored, err := m.Store.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("Get after VerifyMFA: %v", err)
	}
	if stored.MFAVerifiedAt == nil || !stored.MFAVerifiedAt.Equal(verifiedAt) {
		t.Errorf("stored MFAVerifiedAt = %v, want %v", stored.MFAVerifiedAt, verifiedAt)
	}

	c.Advance(time.Minute)
	checked, err := m.Check(testCtx, token)
	if err != nil {
		t.Fatalf("Check after VerifyMFA: %v", err)
	}
	if checked.MFAVerifiedAt == nil || !checked.MFAVerifiedAt.Equal(verifiedAt) {
		t.Errorf("Check returned MFAVerifiedAt = %v, want %v", checked.MFAVerifiedAt, verifiedAt)
	}
}

func TestSecondVerifyMFAFails(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if err := m.VerifyMFA(testCtx, token); err != nil {
		t.Fatalf("first VerifyMFA returned error: %v", err)
	}
	if err := m.VerifyMFA(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("second VerifyMFA = %v, want ErrInvalidSession", err)
	}
	if _, err := m.Check(testCtx, token); err != nil {
		t.Fatalf("Check after failed second VerifyMFA: %v", err)
	}
}

func TestVerifyMFAFailsAfterLogout(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	c.Advance(time.Minute)
	if err := m.Logout(testCtx, token); err != nil {
		t.Fatalf("Logout returned error: %v", err)
	}
	if err := m.VerifyMFA(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("VerifyMFA after Logout = %v, want ErrInvalidSession", err)
	}
}

func TestVerifyMFAFailsAfterIdleTimeout(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	c.Advance(16 * time.Minute)
	if err := m.VerifyMFA(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("VerifyMFA after idle timeout = %v, want ErrInvalidSession", err)
	}
}

func TestVerifyMFAFailsAfterLifetime(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	c.Advance(13 * time.Hour)
	if err := m.VerifyMFA(testCtx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("VerifyMFA after lifetime = %v, want ErrInvalidSession", err)
	}
}

func TestVerifyMFAFailsWithMalformedTokenWithoutStoreCall(t *testing.T) {
	c := &fakeClock{now: testStart}
	store := &countingStore{inner: NewMemoryStore()}
	m := NewManager(store, c.Now)

	cases := []string{
		"SYNTH-unknown-token",
		tenantA + ".",
		tenantA + "." + strings.Repeat("a", 42),
		tenantA + "." + strings.Repeat("a", 44),
	}
	for _, token := range cases {
		if err := m.VerifyMFA(testCtx, token); !errors.Is(err, ErrInvalidSession) {
			t.Errorf("VerifyMFA(%q) = %v, want ErrInvalidSession", token, err)
		}
	}
	if store.gets != 0 {
		t.Errorf("VerifyMFA made %d Get calls after malformed tokens; want 0", store.gets)
	}
}

func TestVerifyMFAFailsWithSwappedTenantPrefix(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	tenantID, err := ParseToken(token)
	if err != nil {
		t.Fatalf("ParseToken: %v", err)
	}
	if tenantID != tenantA {
		t.Fatalf("token tenant = %q; want %q", tenantID, tenantA)
	}
	secret := token[len(tenantID)+1:]
	swapped := tenantB + "." + secret
	if err := m.VerifyMFA(testCtx, swapped); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("VerifyMFA with swapped prefix = %v; want ErrInvalidSession", err)
	}
}

func TestMemoryStoreMarkMFAVerifiedOtherTenantChangesNothing(t *testing.T) {
	store := NewMemoryStore()
	id := HashToken("SYNTH-mfa-scoped-token")
	s := Session{
		ID:         id,
		TenantID:   tenantA,
		UserID:     "SYNTH-user-1",
		CreatedAt:  testStart,
		LastSeenAt: testStart,
	}
	if err := store.Create(testCtx, s); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := store.MarkMFAVerified(testCtx, tenantB, id, testStart.Add(time.Minute)); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("MarkMFAVerified under tenant B returned %v; want ErrInvalidSession", err)
	}
	stored, err := store.Get(testCtx, tenantA, id)
	if err != nil {
		t.Fatalf("Get under tenant A: %v", err)
	}
	if stored.MFAVerifiedAt != nil {
		t.Errorf("MarkMFAVerified under tenant B set MFAVerifiedAt to %v", stored.MFAVerifiedAt)
	}
}

func TestManagerAddMFAFailure(t *testing.T) {
	c := &fakeClock{now: testStart}
	store := &countingStore{inner: NewMemoryStore()}
	m := NewManager(store, c.Now)

	token, err := m.Start(testCtx, tenantA, "SYNTH-user-1")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	for want := 1; want <= 3; want++ {
		n, err := m.AddMFAFailure(testCtx, token)
		if err != nil || n != want {
			t.Fatalf("AddMFAFailure count %d = %d, %v; want %d, nil", want, n, err, want)
		}
	}

	badTokens := []string{
		"SYNTH-unknown-token",
		tenantA + ".",
		tenantA + "." + strings.Repeat("a", 42),
		tenantA + "." + strings.Repeat("a", 44),
	}
	for _, bad := range badTokens {
		n, err := m.AddMFAFailure(testCtx, bad)
		if !errors.Is(err, ErrInvalidSession) || n != 0 {
			t.Errorf("AddMFAFailure(%q) = %d, %v; want 0, ErrInvalidSession", bad, n, err)
		}
	}
	if store.mfaFailures != 3 {
		t.Errorf("store AddMFAFailure calls = %d; want 3", store.mfaFailures)
	}
}
