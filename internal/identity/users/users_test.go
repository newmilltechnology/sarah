package users

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"newmill-platform/internal/authz"
)

const (
	tenantA = "1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"
	tenantB = "2a1b2c3d-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	userA   = "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
)

func testUser(tenantID, id, email string) User {
	return User{
		ID:            id,
		TenantID:      tenantID,
		Email:         email,
		DisplayName:   "SYNTH User",
		Role:          authz.RoleClinician,
		PasswordHash:  "SYNTH-not-a-real-password-hash",
		TOTPSecretEnc: []byte("SYNTH-totp-secret-for-tests"),
		MFAEnabled:    true,
		Synthetic:     true,
	}
}

func TestUserStringGoStringAndLogValueHideSensitiveFields(t *testing.T) {
	u := testUser(tenantA, userA, "SYNTH-user@example.invalid")
	hidden := []string{u.Email, u.PasswordHash, string(u.TOTPSecretEnc)}

	for _, tc := range []struct {
		name string
		text string
	}{
		{"String", u.String()},
		{"GoString", u.GoString()},
	} {
		for _, h := range hidden {
			if strings.Contains(tc.text, h) {
				t.Errorf("%s contains sensitive value %q: %q", tc.name, h, tc.text)
			}
		}
		for _, want := range []string{u.ID, u.TenantID, string(u.Role)} {
			if !strings.Contains(tc.text, want) {
				t.Errorf("%s does not show %q: %q", tc.name, want, tc.text)
			}
		}
	}

	value := u.LogValue()
	if value.Kind() != slog.KindGroup {
		t.Fatalf("LogValue kind = %v; want slog.KindGroup", value.Kind())
	}
	attrs := value.Group()
	got := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		if attr.Value.Kind() != slog.KindString {
			t.Errorf("LogValue attribute %q kind = %v; want slog.KindString", attr.Key, attr.Value.Kind())
		}
		got[attr.Key] = attr.Value.String()
	}
	want := map[string]string{
		"id":        u.ID,
		"tenant_id": u.TenantID,
		"role":      string(u.Role),
	}
	if len(got) != len(want) {
		t.Fatalf("LogValue has %d attributes, want %d", len(got), len(want))
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("LogValue attribute %q = %q; want %q", key, got[key], value)
		}
	}
	for _, attr := range attrs {
		for _, h := range hidden {
			if strings.Contains(attr.Value.String(), h) {
				t.Errorf("LogValue attribute %q contains sensitive value %q", attr.Key, h)
			}
		}
	}
}

func TestUserJSONOmitsPasswordHashAndTOTPSecret(t *testing.T) {
	u := testUser(tenantA, userA, "SYNTH-user@example.invalid")
	data, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	text := string(data)
	for _, h := range []string{u.PasswordHash, string(u.TOTPSecretEnc)} {
		if strings.Contains(text, h) {
			t.Errorf("JSON contains sensitive value %q", h)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		"   ":                          "",
		" SYNTH-User@Example.Invalid ": "synth-user@example.invalid",
		"SYNTH-USER@EXAMPLE.INVALID":   "synth-user@example.invalid",
		"synth-user@example.invalid":   "synth-user@example.invalid",
	}
	for in, want := range cases {
		if got := NormalizeEmail(in); got != want {
			t.Errorf("NormalizeEmail(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestMemoryStoreCreateFindAndGet(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	u := testUser(tenantA, userA, "  SYNTH-User@Example.Invalid  ")

	if err := store.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}
	found, err := store.FindByEmail(ctx, tenantA, " SYNTH-USER@EXAMPLE.INVALID ")
	if err != nil {
		t.Fatalf("FindByEmail: %v", err)
	}
	if found.ID != u.ID || found.TenantID != tenantA {
		t.Errorf("FindByEmail returned %q/%q; want %q/%q", found.ID, found.TenantID, u.ID, tenantA)
	}
	if found.Email != "synth-user@example.invalid" {
		t.Errorf("stored email = %q; want normalized %q", found.Email, "synth-user@example.invalid")
	}
	got, err := store.Get(ctx, tenantA, u.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Email != found.Email {
		t.Errorf("Get email = %q; want %q", got.Email, found.Email)
	}
}

func TestMemoryStoreScopesByTenant(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	u := testUser(tenantA, userA, "SYNTH-user@example.invalid")
	if err := store.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.FindByEmail(ctx, tenantB, u.Email); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindByEmail under tenant B = %v; want ErrNotFound", err)
	}
	if _, err := store.Get(ctx, tenantB, u.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get under tenant B = %v; want ErrNotFound", err)
	}
}

func TestMemoryStoreDuplicateEmail(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	first := testUser(tenantA, userA, "SYNTH-user@example.invalid")
	if err := store.Create(ctx, first); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	second := testUser(tenantA, "1a1b2c3d-0e4f-4567-89ab-cdef01234568", "  SYNTH-USER@EXAMPLE.INVALID  ")
	if err := store.Create(ctx, second); !errors.Is(err, ErrDuplicateEmail) {
		t.Errorf("duplicate Create = %v; want ErrDuplicateEmail", err)
	}
}

func TestMemoryStoreRejectsInvalidUsers(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	cases := []struct {
		name string
		u    User
		want error
	}{
		{"upper tenant", testUser(strings.ToUpper(tenantA), userA, "SYNTH-user@example.invalid"), ErrInvalidID},
		{"non-uuid tenant", testUser("SYNTH-tenant", userA, "SYNTH-user@example.invalid"), ErrInvalidID},
		{"upper user", testUser(tenantA, strings.ToUpper(userA), "SYNTH-user@example.invalid"), ErrInvalidID},
		{"empty email", testUser(tenantA, userA, "   "), ErrInvalidUser},
		{"empty display name", testUser(tenantA, userA, "SYNTH-user@example.invalid"), ErrInvalidUser},
		{"empty password hash", testUser(tenantA, userA, "SYNTH-user@example.invalid"), ErrInvalidUser},
		{"unknown role", testUser(tenantA, userA, "SYNTH-user@example.invalid"), ErrInvalidUser},
	}
	cases[4].u.DisplayName = ""
	cases[5].u.PasswordHash = ""
	cases[6].u.Role = authz.Role("owner")
	for _, tc := range cases {
		if err := store.Create(ctx, tc.u); !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v; want %v", tc.name, err, tc.want)
		}
	}

	if _, err := store.FindByEmail(ctx, strings.ToUpper(tenantA), "x"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("FindByEmail upper tenant = %v; want ErrInvalidID", err)
	}
	if _, err := store.FindByEmail(ctx, tenantA, "   "); !errors.Is(err, ErrInvalidUser) {
		t.Errorf("FindByEmail empty email = %v; want ErrInvalidUser", err)
	}
	if _, err := store.Get(ctx, tenantA, ""); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Get empty id = %v; want ErrInvalidID", err)
	}
}

func TestMemoryStoreAdvanceTOTPStep(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	u := testUser(tenantA, userA, "SYNTH-user@example.invalid")
	if err := store.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}

	advanced, err := store.AdvanceTOTPStep(ctx, tenantA, userA, 10)
	if err != nil || !advanced {
		t.Fatalf("AdvanceTOTPStep higher = %v, %v; want true, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, tenantA, userA, 10)
	if err != nil || advanced {
		t.Errorf("AdvanceTOTPStep equal = %v, %v; want false, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, tenantA, userA, 9)
	if err != nil || advanced {
		t.Errorf("AdvanceTOTPStep lower = %v, %v; want false, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, tenantA, userA, 11)
	if err != nil || !advanced {
		t.Errorf("AdvanceTOTPStep next higher = %v, %v; want true, nil", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, tenantB, userA, 12)
	if advanced || !errors.Is(err, ErrNotFound) {
		t.Errorf("AdvanceTOTPStep wrong clinic = %v, %v; want false, ErrNotFound", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, tenantA, "0a1b2c3d-0e4f-4567-89ab-cdef01234568", 12)
	if advanced || !errors.Is(err, ErrNotFound) {
		t.Errorf("AdvanceTOTPStep unknown user = %v, %v; want false, ErrNotFound", advanced, err)
	}

	advanced, err = store.AdvanceTOTPStep(ctx, strings.ToUpper(tenantA), userA, 12)
	if advanced || !errors.Is(err, ErrInvalidID) {
		t.Errorf("AdvanceTOTPStep invalid tenant = %v, %v; want false, ErrInvalidID", advanced, err)
	}
}
