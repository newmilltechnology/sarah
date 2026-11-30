package conhttp

import (
	"bytes"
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
	"newmill-platform/internal/modules/construction"
)

type rig struct {
	mux                  *http.ServeMux
	actor                authz.Actor
	office, crew, vendor authz.Actor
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
	rg := &rig{mux: http.NewServeMux()}
	rg.office = authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleAdmin, MFAVerified: true}
	rg.crew = authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleFrontDesk, MFAVerified: true}
	rg.vendor = authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleVendor, MFAVerified: true}
	svc, err := construction.New(construction.Deps{Store: construction.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{3}, 32), Crew: construction.DefaultCrew,
		Location: func(context.Context, string) (*time.Location, error) { return time.UTC, nil },
		Now:      func() time.Time { return time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range Routes(svc) {
		rt := rt
		rg.mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, rt.MaxBody)
			rt.Handler(w, r, rg.actor)
		})
	}
	return rg
}

func (rg *rig) do(t *testing.T, a authz.Actor, method, path string, body any) (int, map[string]json.RawMessage) {
	t.Helper()
	rg.actor = a
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	rg.mux.ServeHTTP(w, req)
	out := map[string]json.RawMessage{}
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: body is not JSON: %v", method, path, err)
		}
	}
	return w.Code, out
}

func field[T any](t *testing.T, m map[string]json.RawMessage, key string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(m[key], &v); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	return v
}

func TestRoutesAreUnderTheModulePrefix(t *testing.T) {
	for _, r := range Routes(nil) {
		_, path, _ := strings.Cut(r.Pattern, " ")
		if !strings.HasPrefix(path, "/v1/construction/") || r.MaxBody <= 0 || r.MaxBody > 1<<20 {
			t.Errorf("route %q limit %d", r.Pattern, r.MaxBody)
		}
	}
}

func TestDayOnSite(t *testing.T) {
	rg := newRig(t)
	code, out := rg.do(t, rg.office, "POST", "/v1/construction/sites", map[string]any{"name": "SYNTH Lakeside",
		"info": map[string]string{"hospital": "SYNTH General"}})
	if code != http.StatusCreated {
		t.Fatalf("create site %d", code)
	}
	site := field[construction.Site](t, out, "site")

	if code, _ := rg.do(t, rg.vendor, "GET", "/v1/construction/sites", nil); code != http.StatusForbidden {
		t.Fatalf("vendor sites %d", code)
	}
	code, out = rg.do(t, rg.crew, "GET", "/v1/construction/lists", nil)
	if code != http.StatusOK || len(field[construction.Lists](t, out, "lists").Hazards) != 14 {
		t.Fatalf("lists %d", code)
	}

	code, out = rg.do(t, rg.crew, "POST", "/v1/construction/checks", map[string]any{"site_id": site.ID, "date": "2026-11-30",
		"talk_held": true, "talk_topic": "SYNTH ice", "incident": "none",
		"hazards": []map[string]string{{"kind": "Ice or slippery ground", "severity": "high", "action": "SYNTH salted"}}})
	if code != http.StatusCreated {
		t.Fatalf("check %d", code)
	}
	chk := field[construction.Check](t, out, "check")

	logBody := map[string]any{"site_id": site.ID, "date": "2026-11-30", "status": "saved", "weather": []string{"Snow"},
		"text": map[string]any{"work": "SYNTH framing", "tomorrow": "SYNTH roof"}}
	code, out = rg.do(t, rg.crew, "POST", "/v1/construction/logs", logBody)
	if code != http.StatusCreated {
		t.Fatalf("log %d", code)
	}
	lg := field[construction.Log](t, out, "log")
	if code, _ := rg.do(t, rg.crew, "POST", "/v1/construction/logs", logBody); code != http.StatusConflict {
		t.Fatalf("second log %d", code)
	}
	logBody["version"] = 1
	logBody["text"] = map[string]any{"work": "SYNTH framing and roof", "tomorrow": "SYNTH siding"}
	if code, _ := rg.do(t, rg.crew, "PUT", "/v1/construction/logs/"+lg.ID, logBody); code != http.StatusOK {
		t.Fatalf("update %d", code)
	}
	if code, _ := rg.do(t, rg.crew, "PUT", "/v1/construction/logs/"+lg.ID, logBody); code != http.StatusConflict {
		t.Fatalf("stale update %d", code)
	}
	code, out = rg.do(t, rg.office, "GET", "/v1/construction/logs/"+lg.ID+"/revisions", nil)
	if code != http.StatusOK || len(field[[]construction.Revision](t, out, "revisions")) != 1 {
		t.Fatalf("revisions %d", code)
	}

	code, out = rg.do(t, rg.crew, "GET", "/v1/construction/board?site="+site.ID, nil)
	b := field[construction.Board](t, out, "board")
	if code != http.StatusOK || len(b.Logs) != 1 || b.Logs[0].Tomorrow != "SYNTH siding" || len(b.Hazards) != 1 {
		t.Fatalf("board %d %+v", code, b)
	}
	if code, _ := rg.do(t, rg.crew, "POST", "/v1/construction/hazards/"+chk.Hazards[0].ID+"/clear", nil); code != http.StatusOK {
		t.Fatalf("clear %d", code)
	}
	code, out = rg.do(t, rg.crew, "POST", "/v1/construction/notes", map[string]string{"text": "SYNTH meeting Friday"})
	if code != http.StatusCreated {
		t.Fatalf("note %d", code)
	}
	n := field[construction.Note](t, out, "note")
	if code, _ := rg.do(t, rg.crew, "POST", "/v1/construction/notes/"+n.ID+"/remove", nil); code != http.StatusForbidden {
		t.Fatalf("crew remove %d", code)
	}
	if code, _ := rg.do(t, rg.office, "POST", "/v1/construction/notes/"+n.ID+"/remove", nil); code != http.StatusNoContent {
		t.Fatalf("office remove %d", code)
	}
}

func TestBadInputAndIDs(t *testing.T) {
	rg := newRig(t)
	cases := []struct {
		method, path string
		body         any
		want         int
	}{
		{"GET", "/v1/construction/sites/not-a-uuid", nil, http.StatusNotFound},
		{"GET", "/v1/construction/logs?limit=x", nil, http.StatusBadRequest},
		{"GET", "/v1/construction/logs?from=2026-13-01", nil, http.StatusBadRequest},
		{"POST", "/v1/construction/sites", map[string]any{"name": ""}, http.StatusBadRequest},
		{"POST", "/v1/construction/sites", map[string]any{"name": "x", "extra": 1}, http.StatusBadRequest},
		{"PUT", "/v1/construction/logs/" + rg.crew.UserID, map[string]any{"version": 0}, http.StatusBadRequest},
		{"GET", "/v1/construction/board?site=nope", nil, http.StatusBadRequest},
	}
	for _, c := range cases {
		if code, out := rg.do(t, rg.crew, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.path, code, out["error"], c.want)
		}
	}
	// Errors carry a code only.
	_, out := rg.do(t, rg.crew, "POST", "/v1/construction/sites", map[string]any{"name": strings.Repeat("SYNTH", 40)})
	if len(out) != 1 || string(out["error"]) != `"invalid"` {
		t.Fatalf("error body %v", out)
	}
}
