package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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

// A module route's body is capped at 64 KiB.
func TestModuleRouteBodyLimit(t *testing.T) {
	f := newFixture(t)
	var readErr error
	var n int
	f.handler = New(Deps{
		Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit: audit.NewWriter(f.auditStore), Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now,
		Data: DataDeps{Modules: []ModuleRoute{{
			Pattern: "POST /v1/synthmodule/echo",
			Handler: func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
				b, err := io.ReadAll(r.Body)
				n, readErr = len(b), err
				w.WriteHeader(http.StatusNoContent)
			},
		}}},
	})
	tok := loginVerified(t, f, tenantID, adminEmail)
	do(f.handler, http.MethodPost, "/v1/synthmodule/echo", bytes.Repeat([]byte("a"), moduleBodyBytes), "application/octet-stream", tok)
	if readErr != nil || n != moduleBodyBytes {
		t.Fatalf("a body of exactly the limit was refused: %d %v", n, readErr)
	}
	do(f.handler, http.MethodPost, "/v1/synthmodule/echo", bytes.Repeat([]byte("a"), moduleBodyBytes+1), "application/octet-stream", tok)
	var tooBig *http.MaxBytesError
	if !errors.As(readErr, &tooBig) {
		t.Fatalf("an oversize body was read: %d %v", n, readErr)
	}
}

func TestModulePatternRules(t *testing.T) {
	// Since plan v2 step 2 the client record and scheduling are modules, so
	// their segments are open to modules; only the core's own are not.
	good := []string{"GET /v1/portal/forms", "POST /v1/portal/clients/{id}/links", "/v1/telehealth/x", "GET /v1/synth-mod/a/b",
		"GET /v1/clients", "GET /v1/clients/{id}/x", "GET /v1/appointments/x", "GET /v1/care-team/x", "GET /v1/appointment-types",
		"GET /v1/portal", "GET /v1/portal/"}
	for _, p := range good {
		if err := checkModulePattern(p); err != nil {
			t.Errorf("%q refused", p)
		}
	}
	bad := []string{
		"GET /v1/login/x", "POST /v1/mfa/verify", "GET /v1/admin/x", "GET /v1/uploads/x", "POST /v1/uploads",
		"GET /v1/keys/x", "GET /v1/staff/x", "POST /v1/enroll/x", "GET /v1/me/x", "POST /v1/logout/x",

		"GET /v1/", "GET /", "/", "GET /v2/portal/x", "GET /portal/x",
		"GET /v1/Portal/x", "GET /v1/../admin/x", "get /v1/portal/x", "GET example.invalid/v1/portal/x", "",
	}
	for _, p := range bad {
		if err := checkModulePattern(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	for _, p := range []string{"GET /v1/admin/settings", "GET /v1/staff"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("New did not panic on %q", p)
				}
			}()
			New(Deps{Data: DataDeps{Modules: []ModuleRoute{{Pattern: p, Handler: func(http.ResponseWriter, *http.Request, authz.Actor) {}}}}})
		}()
	}
	defer func() {
		if recover() == nil {
			t.Error("New did not panic on a nil handler")
		}
	}()
	New(Deps{Data: DataDeps{Modules: []ModuleRoute{{Pattern: "GET /v1/synthmodule/x"}}}})
}
