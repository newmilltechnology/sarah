package sthttp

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
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/stafftime"
)

type rig struct {
	mux      *http.ServeMux
	now      time.Time
	adm, emp authz.Actor
	actor    authz.Actor
}

func newRig(t *testing.T) *rig {
	t.Helper()
	id := func() string {
		v, err := ids.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tenant := id()
	rg := &rig{now: time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)}
	dir := users.NewMemoryStore()
	mk := func(role authz.Role, name string) authz.Actor {
		a := authz.Actor{TenantID: tenant, UserID: id(), Role: role, MFAVerified: true}
		if err := dir.Create(context.Background(), users.User{ID: a.UserID, TenantID: tenant, Email: name + "@example.invalid",
			DisplayName: "SYNTH " + name, Role: role, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	rg.adm, rg.emp = mk(authz.RoleAdmin, "admin"), mk(authz.RoleFrontDesk, "staff")
	svc, err := stafftime.New(stafftime.Deps{Store: stafftime.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		Staff: dir, Now: func() time.Time { return rg.now },
		Config: func(context.Context, string) (stafftime.Config, error) {
			return stafftime.Config{Pay: stafftime.Weekly, Anchor: stafftime.Date(2026, 1, 4), Workweek: time.Sunday,
				OvertimeWeekly: 2400, Loc: time.UTC}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	rg.mux = http.NewServeMux()
	for _, r := range Routes(svc) {
		if r.MaxBody != 4096 || !strings.Contains(r.Pattern, " /v1/stafftime/") {
			t.Fatalf("route %q", r.Pattern)
		}
		h := r.Handler
		rg.mux.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, rg.actor) })
	}
	return rg
}

func (rg *rig) do(t *testing.T, a authz.Actor, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rg.actor = a
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	rg.mux.ServeHTTP(w, req)
	return w
}

func want(t *testing.T, w *httptest.ResponseRecorder, status int, sub string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), sub) {
		t.Fatalf("got %d %s, want %d containing %q", w.Code, w.Body.String(), status, sub)
	}
}

func TestFlowOverHTTP(t *testing.T) {
	rg := newRig(t)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/clock-in", ""), 201, `"clock_out":null`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/clock-in", `{}`), 409, `"conflict"`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/current", ""), 200, `"source":"self"`)
	rg.now = rg.now.Add(8 * time.Hour)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/clock-out", `{"note":"SYNTH done"}`), 200, `"note":"SYNTH done"`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/periods?around=2026-11-23", ""), 200, `{"start":"2026-11-22","end":"2026-11-28"}`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/timesheets?period_start=2026-11-22", ""), 200, `"regular_minutes":480`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/timesheets?period_start=2026-11-23", ""), 400, `"invalid"`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/timesheets?period_start=2026-11-22&user_id="+rg.adm.UserID, ""), 403, `"forbidden"`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/timesheets/submit", `{"period_start":"2026-11-22"}`), 200, `"status":"submitted"`)

	rg.now = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	want(t, rg.do(t, rg.adm, "POST", "/v1/stafftime/exports", `{"period_start":"2026-11-22"}`), 409, `"user_ids":["`+rg.emp.UserID+`"]`)
	want(t, rg.do(t, rg.adm, "POST", "/v1/stafftime/timesheets/approve", `{"user_id":"`+rg.emp.UserID+`","period_start":"2026-11-22"}`), 200, `"status":"approved"`)
	want(t, rg.do(t, rg.adm, "PUT", "/v1/stafftime/people/"+rg.emp.UserID, `{"payroll_ref":"SYNTH-9"}`), 204, ``)
	w := rg.do(t, rg.adm, "POST", "/v1/stafftime/exports", `{"period_start":"2026-11-22"}`)
	want(t, w, 201, "SYNTH-9,SYNTH staff,2026-11-22,2026-11-28,2026-11-22,8.00,0.00,8.00\r\n")
	if w.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="payroll-2026-11-22-to-2026-11-28.csv"` ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers %v", w.Header())
	}
	want(t, rg.do(t, rg.adm, "GET", "/v1/stafftime/exports/"+w.Header().Get("X-Export-Id"), ""), 200, "SYNTH-9,")
	want(t, rg.do(t, rg.adm, "GET", "/v1/stafftime/exports/SYNTH", ""), 404, `"not_found"`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/exports", `{"period_start":"2026-11-22"}`), 403, `"forbidden"`)

	var got struct {
		Timesheets []stafftime.SummaryRow `json:"timesheets"`
	}
	w = rg.do(t, rg.adm, "GET", "/v1/stafftime/summary?period_start=2026-11-22", "")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Timesheets) != 2 {
		t.Fatalf("summary %s", w.Body.String())
	}
	want(t, rg.do(t, rg.adm, "POST", "/v1/stafftime/timesheets/reopen", `{"user_id":"`+rg.emp.UserID+`","period_start":"2026-11-22","reason":"SYNTH fix"}`), 200, `"status":"open"`)
}

func TestPunchRoutesAndBodies(t *testing.T) {
	rg := newRig(t)
	body := `{"user_id":"` + rg.emp.UserID + `","clock_in":"2026-11-22T09:00:00Z","clock_out":"2026-11-22T12:00:00Z","reason":"SYNTH missed"}`
	w := rg.do(t, rg.adm, "POST", "/v1/stafftime/punches", body)
	want(t, w, 201, `"source":"admin"`)
	var got struct {
		Punch stafftime.Punch `json:"punch"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want(t, rg.do(t, rg.adm, "PUT", "/v1/stafftime/punches/"+got.Punch.ID,
		`{"clock_in":"2026-11-22T09:00:00Z","clock_out":"2026-11-22T13:00:00Z","reason":"SYNTH fix"}`), 200, `"edited":true`)
	// The edit route takes no user_id; unknown fields are refused.
	want(t, rg.do(t, rg.adm, "PUT", "/v1/stafftime/punches/"+got.Punch.ID, body), 400, `"invalid"`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/punches", body), 403, `"forbidden"`)
	want(t, rg.do(t, rg.adm, "PUT", "/v1/stafftime/punches/SYNTH", `{}`), 404, `"not_found"`)
	// A JSON body must say so.
	rg.actor = rg.emp
	req := httptest.NewRequest("POST", "/v1/stafftime/clock-in", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	w = httptest.NewRecorder()
	rg.mux.ServeHTTP(w, req)
	want(t, w, 400, `"invalid"`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/timesheets/submit", `{"period_start":"2026-11-22","extra":1}`), 400, `"invalid"`)
	want(t, rg.do(t, rg.emp, "GET", "/v1/stafftime/periods?around=SYNTH", ""), 400, `"invalid"`)
	// Clocking in on a submitted period is locked.
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/timesheets/submit", `{"period_start":"2026-11-22"}`), 200, `submitted`)
	want(t, rg.do(t, rg.emp, "POST", "/v1/stafftime/clock-in", ""), 409, `"locked"`)
}
