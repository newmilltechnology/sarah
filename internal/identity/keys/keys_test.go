package keys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
)

const (
	synthTenant  = "9e9e9e9e-0000-4000-8000-000000000001"
	synthTenantB = "9e9e9e9e-0000-4000-8000-000000000002"
	synthUser    = "9e9e9e9e-0000-4000-8000-0000000000a1"
	synthUser2   = "9e9e9e9e-0000-4000-8000-0000000000a2"
)

var synthAt = time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func synthKey(t *testing.T, tenantID, userID string, cred byte) Key {
	return Key{ID: newID(t), TenantID: tenantID, UserID: userID, CredentialID: []byte{0x5e, cred},
		PublicKey: []byte{0x5e, 0x01}, Name: "  SYNTH key  ", CreatedAt: synthAt, Synthetic: true}
}

func TestAddListMarkRemove(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	k := synthKey(t, synthTenant, synthUser, 1)
	if err := s.Add(ctx, k); err != nil {
		t.Fatalf("Add: %v", err)
	}
	list, err := s.ListActive(ctx, synthTenant, synthUser)
	if err != nil || len(list) != 1 || list[0].Name != "SYNTH key" {
		t.Fatalf("ListActive = %v, %v; want one key, name trimmed", list, err)
	}
	if other, _ := s.ListActive(ctx, synthTenantB, synthUser); len(other) != 0 {
		t.Fatal("another clinic sees the key")
	}
	if err := s.MarkUsed(ctx, synthTenant, k.ID, 3, synthAt); err != nil {
		t.Fatalf("MarkUsed 3: %v", err)
	}
	for _, n := range []uint32{3, 2, 0} {
		if err := s.MarkUsed(ctx, synthTenant, k.ID, n, synthAt); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("MarkUsed %d after 3 = %v; want ErrInvalidKey", n, err)
		}
	}
	if err := s.MarkUsed(ctx, synthTenantB, k.ID, 4, synthAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkUsed from another clinic = %v; want ErrNotFound", err)
	}
	list, _ = s.ListActive(ctx, synthTenant, synthUser)
	if list[0].SignCount != 3 || list[0].LastUsedAt == nil {
		t.Fatalf("after MarkUsed key = %d, %v", list[0].SignCount, list[0].LastUsedAt)
	}
	if err := s.Remove(ctx, synthTenant, synthUser2, k.ID, synthAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("Remove by another user = %v; want ErrNotFound", err)
	}
	if err := s.Remove(ctx, synthTenant, synthUser, k.ID, synthAt); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := s.Remove(ctx, synthTenant, synthUser, k.ID, synthAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("Remove twice = %v; want ErrNotFound", err)
	}
	if list, _ := s.ListActive(ctx, synthTenant, synthUser); len(list) != 0 {
		t.Errorf("ListActive after Remove = %v; want none", list)
	}
	if err := s.MarkUsed(ctx, synthTenant, k.ID, 9, synthAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkUsed of a removed key = %v; want ErrNotFound", err)
	}
}

func TestZeroSignCountsMayRepeat(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	k := synthKey(t, synthTenant, synthUser, 1)
	if err := s.Add(ctx, k); err != nil {
		t.Fatalf("Add: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.MarkUsed(ctx, synthTenant, k.ID, 0, synthAt); err != nil {
			t.Fatalf("MarkUsed 0 (try %d): %v", i, err)
		}
	}
	if !SignCountAdvances(0, 0) || SignCountAdvances(5, 5) || SignCountAdvances(5, 0) || !SignCountAdvances(5, 6) {
		t.Error("SignCountAdvances does not follow the rule")
	}
}

func TestFiveKeysAtMost(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	var first Key
	for i := 0; i < MaxActiveKeys; i++ {
		k := synthKey(t, synthTenant, synthUser, byte(i))
		if i == 0 {
			first = k
		}
		if err := s.Add(ctx, k); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	if err := s.Add(ctx, synthKey(t, synthTenant, synthUser, 9)); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("sixth Add = %v; want ErrTooManyKeys", err)
	}
	if err := s.Add(ctx, synthKey(t, synthTenant, synthUser2, 10)); err != nil {
		t.Fatalf("another user's first key: %v", err)
	}
	if err := s.Remove(ctx, synthTenant, synthUser, first.ID, synthAt); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := s.Add(ctx, synthKey(t, synthTenant, synthUser, 11)); err != nil {
		t.Fatalf("Add after a removal: %v", err)
	}
}

func TestDuplicatesRefused(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	k := synthKey(t, synthTenant, synthUser, 1)
	if err := s.Add(ctx, k); err != nil {
		t.Fatalf("Add: %v", err)
	}
	same := synthKey(t, synthTenant, synthUser2, 1)
	if err := s.Add(ctx, same); !errors.Is(err, ErrDuplicate) {
		t.Errorf("same credential id in the clinic = %v; want ErrDuplicate", err)
	}
	sameID := synthKey(t, synthTenant, synthUser, 2)
	sameID.ID = k.ID
	if err := s.Add(ctx, sameID); !errors.Is(err, ErrDuplicate) {
		t.Errorf("same key id = %v; want ErrDuplicate", err)
	}
	if err := s.Add(ctx, synthKey(t, synthTenantB, synthUser, 1)); err != nil {
		t.Errorf("same credential id in another clinic: %v", err)
	}
}

func TestBadInputRefused(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	bad := map[string]func(k Key) Key{
		"tenant":        func(k Key) Key { k.TenantID = "SYNTH"; return k },
		"upper user":    func(k Key) Key { k.UserID = strings.ToUpper(k.UserID); return k },
		"empty name":    func(k Key) Key { k.Name = "   "; return k },
		"long name":     func(k Key) Key { k.Name = strings.Repeat("n", MaxNameRunes+1); return k },
		"no credential": func(k Key) Key { k.CredentialID = nil; return k },
		"no public key": func(k Key) Key { k.PublicKey = nil; return k },
		"no time":       func(k Key) Key { k.CreatedAt = time.Time{}; return k },
	}
	for name, f := range bad {
		err := s.Add(ctx, f(synthKey(t, synthTenant, synthUser, 1)))
		if !errors.Is(err, ErrInvalidKey) && !errors.Is(err, ErrInvalidID) {
			t.Errorf("Add with a bad %s = %v; want ErrInvalidKey or ErrInvalidID", name, err)
		}
	}
	if k := synthKey(t, synthTenant, synthUser, 1); true {
		k.Name = strings.Repeat("é", MaxNameRunes)
		if err := s.Add(ctx, k); err != nil {
			t.Errorf("Add with a 40-character name: %v", err)
		}
	}
	if _, err := s.ListActive(ctx, "SYNTH", synthUser); !errors.Is(err, ErrInvalidID) {
		t.Errorf("ListActive bad tenant = %v; want ErrInvalidID", err)
	}
}

func TestKeyPrintsIDsOnly(t *testing.T) {
	k := synthKey(t, synthTenant, synthUser, 0x7a)
	k.Name = "SYNTH-name-not-shown"
	var sb strings.Builder
	slog.New(slog.NewTextHandler(&sb, nil)).Info("x", "key", k)
	for _, out := range []string{k.String(), fmt.Sprintf("%#v", k), fmt.Sprintf("%v", k), sb.String()} {
		if strings.Contains(out, "SYNTH-name-not-shown") || strings.Contains(out, "PublicKey") || strings.Contains(out, "[94 122]") {
			t.Errorf("a key printed more than its ids: %s", out)
		}
		if !strings.Contains(out, k.ID) {
			t.Errorf("a key printed without its id: %s", out)
		}
	}
}

func TestWebAuthnUser(t *testing.T) {
	u := users.User{ID: synthUser, TenantID: synthTenant, Email: "synth@example.invalid", DisplayName: "SYNTH User", Role: authz.RoleAdmin}
	k := synthKey(t, synthTenant, synthUser, 1)
	k.SignCount, k.BackupEligible, k.BackupState, k.AAGUID = 7, true, true, make([]byte, 16)
	w := WebAuthnUser{User: u, Keys: []Key{k}}
	raw, _ := ids.ParseUUID(synthUser)
	if string(w.WebAuthnID()) != string(raw[:]) || len(w.WebAuthnID()) != 16 {
		t.Error("WebAuthnID is not the 16 raw bytes of the user id")
	}
	if w.WebAuthnName() != u.Email || w.WebAuthnDisplayName() != u.DisplayName {
		t.Error("WebAuthnName or WebAuthnDisplayName wrong")
	}
	creds := w.WebAuthnCredentials()
	if len(creds) != 1 || string(creds[0].ID) != string(k.CredentialID) || creds[0].Authenticator.SignCount != 7 ||
		!creds[0].Flags.BackupEligible || !creds[0].Flags.BackupState || len(creds[0].Authenticator.AAGUID) != 16 {
		t.Errorf("WebAuthnCredentials did not carry the stored key")
	}
	if got, ok := FindByCredentialID(w.Keys, k.CredentialID); !ok || got.ID != k.ID {
		t.Error("FindByCredentialID missed the key")
	}
	if len(Descriptors(w.Keys)) != 1 {
		t.Error("Descriptors did not list the key")
	}
	if _, err := NewRelyingParty("wails.localhost", []string{"http://wails.localhost"}); err != nil {
		t.Fatalf("NewRelyingParty: %v", err)
	}
	if _, err := NewRelyingParty("", nil); err == nil {
		t.Error("NewRelyingParty with nothing succeeded")
	}
}
