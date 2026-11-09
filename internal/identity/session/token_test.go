package session

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewTokenShapeAndUniqueness(t *testing.T) {
	token, err := NewToken(tenantA)
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if !strings.HasPrefix(token, tenantA+".") {
		t.Errorf("token prefix = %q; want %q", token, tenantA+".")
	}
	if strings.Count(token, ".") != 1 {
		t.Errorf("token has %d dots; want 1", strings.Count(token, "."))
	}
	secret := token[len(tenantA)+1:]
	if len(secret) != 43 {
		t.Errorf("secret has %d characters; want 43", len(secret))
	}
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("secret is not base64url: %v", err)
	}
	if len(raw) != TokenBytes {
		t.Errorf("secret decodes to %d bytes; want %d", len(raw), TokenBytes)
	}

	other, err := NewToken(tenantA)
	if err != nil {
		t.Fatalf("second NewToken: %v", err)
	}
	if token == other {
		t.Error("two NewToken calls returned the same token")
	}
}

func TestNewTokenRefusesInvalidTenantID(t *testing.T) {
	cases := []string{
		"",
		strings.ToUpper(tenantA),
		"SYNTH-tenant-1",
		strings.ReplaceAll(tenantA, "-", ""),
		tenantA[:35],
		tenantA + "0",
		strings.ToUpper("1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"),
	}
	for _, tenantID := range cases {
		if _, err := NewToken(tenantID); !errors.Is(err, ErrInvalidTenantID) {
			t.Errorf("NewToken(%q) returned %v; want ErrInvalidTenantID", tenantID, err)
		}
	}
}

func TestParseTokenRefusesBadTokens(t *testing.T) {
	secret := strings.Repeat("a", 43)
	cases := []string{
		secret,
		tenantA + ".",
		tenantA + "." + strings.Repeat("a", 42),
		tenantA + "." + strings.Repeat("a", 44),
		tenantA + "." + strings.Repeat("a", 42) + "/",
		strings.ToUpper(tenantA) + "." + secret,
		tenantA + "." + secret[:20] + "." + secret[20:42],
	}
	for _, token := range cases {
		if _, err := ParseToken(token); !errors.Is(err, ErrInvalidSession) {
			t.Errorf("ParseToken(%q) returned %v; want ErrInvalidSession", token, err)
		}
	}

	token, err := NewToken(tenantA)
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	tenantID, err := ParseToken(token)
	if err != nil {
		t.Fatalf("ParseToken: %v", err)
	}
	if tenantID != tenantA {
		t.Errorf("ParseToken tenant = %q; want %q", tenantID, tenantA)
	}
}

type countingStore struct {
	inner         Store
	creates       int
	gets          int
	touches       int
	revokes       int
	mfaFailures   int
	lastGetTenant string
}

func (c *countingStore) Create(ctx context.Context, s Session) error {
	c.creates++
	return c.inner.Create(ctx, s)
}

func (c *countingStore) Get(ctx context.Context, tenantID, id string) (Session, error) {
	c.gets++
	c.lastGetTenant = tenantID
	return c.inner.Get(ctx, tenantID, id)
}

func (c *countingStore) Touch(ctx context.Context, tenantID, id string, at time.Time) error {
	c.touches++
	return c.inner.Touch(ctx, tenantID, id, at)
}

func (c *countingStore) Revoke(ctx context.Context, tenantID, id string, at time.Time) error {
	c.revokes++
	return c.inner.Revoke(ctx, tenantID, id, at)
}

func (c *countingStore) RevokeAllForUser(ctx context.Context, tenantID, userID string, at time.Time) error {
	return c.inner.RevokeAllForUser(ctx, tenantID, userID, at)
}

func (c *countingStore) MarkMFAVerified(ctx context.Context, tenantID, id string, at time.Time) error {
	return c.inner.MarkMFAVerified(ctx, tenantID, id, at)
}

func (c *countingStore) AddMFAFailure(ctx context.Context, tenantID, id string) (int, error) {
	c.mfaFailures++
	return c.inner.AddMFAFailure(ctx, tenantID, id)
}

func TestSwappedTenantPrefixFailsCheck(t *testing.T) {
	c := &fakeClock{now: testStart}
	inner := NewMemoryStore()
	store := &countingStore{inner: inner}
	m := NewManager(store, c.Now)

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
	if _, err := m.Check(testCtx, swapped); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("Check with swapped prefix returned %v; want ErrInvalidSession", err)
	}
	if store.gets != 1 {
		t.Errorf("Check made %d Get calls; want 1", store.gets)
	}
	if store.lastGetTenant != tenantB {
		t.Errorf("Check ran Get under tenant %q; want %q", store.lastGetTenant, tenantB)
	}
	if store.touches != 0 {
		t.Errorf("Check made %d Touch calls after the failed Get; want 0", store.touches)
	}

	stored, err := inner.Get(testCtx, tenantA, HashToken(token))
	if err != nil {
		t.Fatalf("original tenant A session is missing: %v", err)
	}
	if stored.TenantID != tenantA {
		t.Errorf("stored session tenant = %q; want %q", stored.TenantID, tenantA)
	}
}

func TestMalformedTokenNeverReachesStore(t *testing.T) {
	c := &fakeClock{now: testStart}
	store := &countingStore{inner: NewMemoryStore()}
	m := NewManager(store, c.Now)

	cases := []string{
		"SYNTH-unknown-token",
		tenantA + ".",
		tenantA + "." + strings.Repeat("a", 42),
		tenantA + "." + strings.Repeat("a", 44),
		tenantA + "." + strings.Repeat("a", 42) + "/",
		tenantA + "." + strings.Repeat("a", 20) + "." + strings.Repeat("a", 22),
	}
	for _, token := range cases {
		if _, err := m.Check(testCtx, token); !errors.Is(err, ErrInvalidSession) {
			t.Errorf("Check(%q) returned %v; want ErrInvalidSession", token, err)
		}
		if err := m.Logout(testCtx, token); err != nil {
			t.Errorf("Logout(%q) returned %v; want nil", token, err)
		}
	}
	if store.gets != 0 || store.touches != 0 || store.revokes != 0 || store.creates != 0 {
		t.Errorf("store calls after malformed tokens: creates=%d gets=%d touches=%d revokes=%d; want all 0",
			store.creates, store.gets, store.touches, store.revokes)
	}
}
