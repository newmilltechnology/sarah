package clshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	cls "newmill-platform/internal/modules/classes"
)

func TestClassesOverHTTP(t *testing.T) {
	id := func() string {
		v, err := ids.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tenant := id()
	adm := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleAdmin, MFAVerified: true}
	desk := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleFrontDesk, MFAVerified: true}
	coach := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleClinician, MFAVerified: true}
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	svc, err := cls.New(cls.Deps{Store: cls.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		Customers: func(context.Context, authz.Actor, string) error { return nil },
		Staff:     func(context.Context, string, string) error { return nil },
		Now:       func() time.Time { return now }, Today: func() time.Time { return now.Truncate(24 * time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	var actor authz.Actor
	for _, rt := range Routes(svc) {
		rt := rt
		if !strings.Contains(rt.Pattern, " /v1/classes/") {
			t.Fatalf("route %q", rt.Pattern)
		}
		mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { rt.Handler(w, r, actor) })
	}
	do := func(a authz.Actor, method, path, body string) *httptest.ResponseRecorder {
		actor = a
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(adm, "POST", "/v1/classes/classes", `{"title":"SYNTH Swim 1","staff_ids":["`+coach.UserID+`"],"capacity":6,"per_staff":1}`)
	if rec.Code != 200 {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	var c cls.Class
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	rec = do(desk, "POST", "/v1/classes/classes/"+c.ID+"/schedule", `{"start":"2026-12-08T17:00:00Z","minutes":45,"weeks":2}`)
	if rec.Code != 200 {
		t.Fatalf("schedule %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Sessions []cls.Session `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Sessions) != 2 {
		t.Fatalf("sessions %v %d", err, len(out.Sessions))
	}
	ss := out.Sessions[0]
	if rec := do(desk, "POST", "/v1/classes/sessions/"+ss.ID+"/book", `{"attendee_id":"`+id()+`"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"booked"`) {
		t.Fatalf("book %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "POST", "/v1/classes/sessions/"+ss.ID+"/book", `{"attendee_id":"`+id()+`"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"waitlisted"`) {
		t.Fatalf("waitlist %d %s", rec.Code, rec.Body)
	}
	if rec := do(coach, "POST", "/v1/classes/sessions/"+ss.ID+"/book", `{"attendee_id":"`+id()+`"}`); rec.Code != 403 {
		t.Fatalf("coach books %d", rec.Code)
	}
	if rec := do(coach, "GET", "/v1/classes/sessions/"+ss.ID, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cap":1`) {
		t.Fatalf("roster %d %s", rec.Code, rec.Body)
	}
	if rec := do(coach, "GET", "/v1/classes/teaching?day=2026-12-08", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), ss.ID) {
		t.Fatalf("teaching %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "GET", "/v1/classes/sessions?from=2026-12-08&to=2026-12-31", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"waiting":1`) {
		t.Fatalf("sessions %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "POST", "/v1/classes/sessions/"+ss.ID+"/cancel", `{"version":2}`); rec.Code != 409 {
		t.Fatalf("stale cancel %d", rec.Code)
	}
	if rec := do(desk, "GET", "/v1/classes/classes/SYNTH", ""); rec.Code != 404 {
		t.Fatalf("bad id %d", rec.Code)
	}
}
