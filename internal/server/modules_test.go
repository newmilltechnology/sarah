package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/session"
)

// A module's routes are mounted behind the same sign-in and MFA check as the
// core's data routes, and get the caller as an actor.
func TestModuleRoutesNeedAVerifiedSession(t *testing.T) {
	f := newFixture(t)
	var got authz.Actor
	f.handler = New(Deps{
		Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit: audit.NewWriter(f.auditStore), Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now,
		Data: DataDeps{Modules: []ModuleRoute{{
			Pattern: "GET /v1/synthmodule/ping",
			Handler: func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
				got = a
				writeJSON(w, http.StatusOK, map[string]string{"role": string(a.Role)})
			},
		}}},
	})
	pre := tokenFrom(login(f, email, f.password, tenantID))
	assertStatus(t, call(t, f, http.MethodGet, "/v1/synthmodule/ping", "", nil), http.StatusUnauthorized)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/synthmodule/ping", pre, nil), http.StatusUnauthorized)
	if got.UserID != "" {
		t.Fatal("handler ran without a verified session")
	}
	tok := loginVerified(t, f, tenantID, adminEmail)
	rec := call(t, f, http.MethodGet, "/v1/synthmodule/ping", tok, nil)
	assertStatus(t, rec, http.StatusOK)
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if got.TenantID != tenantID || !got.MFAVerified || got.UserID == "" || body["role"] != string(authz.RoleAdmin) {
		t.Fatalf("actor not passed: %+v", got.Role)
	}
	// Without the module, the path is an unknown route.
	plain := newFixture(t)
	ptok := loginVerified(t, plain, tenantID, adminEmail)
	assertStatus(t, call(t, plain, http.MethodGet, "/v1/synthmodule/ping", ptok, nil), http.StatusNotFound)
}
