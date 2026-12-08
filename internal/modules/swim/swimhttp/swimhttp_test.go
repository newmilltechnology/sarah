package swimhttp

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
	"newmill-platform/internal/modules/swim"
)

func TestSwimOverHTTP(t *testing.T) {
	id := func() string {
		v, err := ids.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tenant, child, parent := id(), id(), id()
	admin := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleAdmin, MFAVerified: true}
	desk := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleFrontDesk, MFAVerified: true}
	clock := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	svc, err := swim.New(swim.Deps{Store: swim.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		Customers: func(context.Context, authz.Actor, string) error { return nil },
		Now:       func() time.Time { clock = clock.Add(time.Minute); return clock }})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	var actor authz.Actor
	for _, rt := range Routes(svc) {
		rt := rt
		if !strings.Contains(rt.Pattern, " /v1/swim/") {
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
	if rec := do(desk, "PUT", "/v1/swim/programme", `{"version":0,"levels":[]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("desk saved programme: %d", rec.Code)
	}
	rec := do(admin, "PUT", "/v1/swim/programme", `{"version":0,"levels":[{"name":"SYNTH Starfish","ratio":4,
		"skills":[{"name":"SYNTH Float"}]},{"name":"SYNTH Turtle","ratio":6}]}`)
	if rec.Code != 200 {
		t.Fatalf("save programme: %d %s", rec.Code, rec.Body)
	}
	var p swim.Programme
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || len(p.Levels) != 2 {
		t.Fatalf("programme %v %s", err, rec.Body)
	}
	rec = do(desk, "POST", "/v1/swim/swimmers", `{"customer_id":"`+child+`","level_id":"`+p.Levels[0].ID+`","guardians":["`+parent+`"]}`)
	if rec.Code != 200 {
		t.Fatalf("enrol: %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "POST", "/v1/swim/swimmers/"+child+"/move-up", `{"version":1}`); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "not_ready") {
		t.Fatalf("move up not ready: %d %s", rec.Code, rec.Body)
	}
	rec = do(desk, "POST", "/v1/swim/swimmers/"+child+"/marks", `{"skill_id":"`+p.Levels[0].Skills[0].ID+`","mark":"achieved"}`)
	if rec.Code != 200 {
		t.Fatalf("mark: %d %s", rec.Code, rec.Body)
	}
	rec = do(desk, "GET", "/v1/swim/swimmers/"+child, "")
	var pr swim.Progress
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &pr) != nil || !pr.Ready {
		t.Fatalf("progress: %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "POST", "/v1/swim/swimmers/"+child+"/move-up", `{"version":1}`); rec.Code != 200 {
		t.Fatalf("move up: %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "GET", "/v1/swim/swimmers", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), child) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := do(desk, "GET", "/v1/swim/swimmers/not-a-uuid", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", rec.Code)
	}
	if rec := do(desk, "POST", "/v1/swim/swimmers", `{"customer_id":`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", rec.Code)
	}
}
