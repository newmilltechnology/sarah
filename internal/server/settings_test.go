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
	"newmill-platform/internal/settings"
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

func TestModuleSettingsRoutes(t *testing.T) {
	f := newFixture(t)
	reg := settings.NewRegistry()
	if err := reg.Register(
		settings.Def{Key: "notes.cosign_required", Label: "Co-sign", Kind: settings.Bool, Default: "false"},
		settings.Def{Key: "claims.payer", Label: "Payer", Kind: settings.Choice, Default: "none", Choices: []string{"none", "SYNTH"}},
	); err != nil {
		t.Fatal(err)
	}
	f.handler = New(Deps{Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now), Audit: audit.NewWriter(f.auditStore),
		Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now, Log: slog.New(slog.NewTextHandler(f.logBuf, nil)),
		Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore(), Locks: settings.Locks{"claims.*"}}})
	admin := loginVerified(t, f, tenantID, adminEmail)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/settings", admin, map[string]string{"key": "notes.cosign_required", "value": "true"}), http.StatusNoContent)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/settings", admin, map[string]string{"key": "notes.cosign_required", "value": "maybe"}), http.StatusBadRequest)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/settings", admin, map[string]string{"key": "claims.payer", "value": "SYNTH"}), http.StatusForbidden)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/settings", admin, map[string]string{"key": "no.such", "value": "x"}), http.StatusNotFound)
	rec := call(t, f, http.MethodGet, "/v1/admin/settings", admin, nil)
	body := rec.Body.String()
	if !strings.Contains(body, `"key":"notes.cosign_required"`) || !strings.Contains(body, `"value":"true"`) || !strings.Contains(body, `"locked":true`) {
		t.Fatalf("settings = %s", body)
	}
	f.clock.Add(31e9)
	clin := loginVerified(t, f, tenantID, email)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/admin/settings", clin, nil), http.StatusForbidden)
	events := auditOf(t, f)
	if !hasEvent(events, "settings.change", "allow") || !hasEvent(events, "settings.locked", "deny") {
		t.Fatalf("audit = %v", actions(events))
	}
	for _, e := range events {
		if strings.Contains(e.ObjectID, "true") {
			t.Fatal("a setting's value reached the audit chain")
		}
	}
}
