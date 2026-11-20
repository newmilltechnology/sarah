package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/identity/session"
)

func TestSecondStepOffSignsInOnThePassword(t *testing.T) {
	f := newFixture(t)
	admin := loginVerified(t, f, otherTenantID, otherAdminEmail)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/switches", admin, map[string]string{"switch": "mfa", "level": "lower"}), http.StatusOK)

	rec := login(f, otherAdminEmail, f.password, otherTenantID)
	assertStatus(t, rec, http.StatusOK)
	var lr loginResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &lr)
	if lr.MFARequired {
		t.Fatal("a clinic with the second step off still asked for it")
	}
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/me", nil, "", lr.Token), http.StatusOK)
	all, _ := f.auditStore.All(context.Background(), otherTenantID)
	if !hasEvent(all, "auth.mfa.skipped", "allow") {
		t.Fatal("the skipped second step was not audited")
	}
	assertStatus(t, login(f, otherAdminEmail, "SYNTH-wrong", otherTenantID), http.StatusUnauthorized)

	// A HIPAA-covered clinic still asks, whatever is tried.
	rec = login(f, email, f.password, tenantID)
	_ = json.Unmarshal(rec.Body.Bytes(), &lr)
	if !lr.MFARequired {
		t.Fatal("a HIPAA-covered clinic skipped the second step")
	}
}

func TestLockedSettingsCannotChange(t *testing.T) {
	f := newFixture(t)
	f.handler = New(Deps{Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now), Audit: audit.NewWriter(f.auditStore),
		Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now, Log: slog.New(slog.NewTextHandler(f.logBuf, nil)),
		LockedSettings: []string{"mfa"}})
	admin := loginVerified(t, f, otherTenantID, otherAdminEmail)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/switches", admin, map[string]string{"switch": "mfa", "level": "lower"}), http.StatusForbidden)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/switches", admin, map[string]string{"switch": "audit_reads", "level": "lower"}), http.StatusOK)
	rec := call(t, f, http.MethodGet, "/v1/admin/switches", admin, nil)
	if !strings.Contains(rec.Body.String(), `"locked":["mfa"]`) {
		t.Fatalf("switches = %s", rec.Body.String())
	}
	all, _ := f.auditStore.All(context.Background(), otherTenantID)
	if !hasEvent(all, "admin.switches.locked", "deny") {
		t.Fatal("the locked change was not audited")
	}
}
