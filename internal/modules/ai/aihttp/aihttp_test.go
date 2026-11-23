package aihttp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const fNote = "aihttp_test.note"

// escapedB is "<b>" as the JSON encoder escapes it: backslash, u003c, b,
// backslash, u003e.
var escapedB = string([]byte{'\\', 'u', '0', '0', '3', 'c', 'b', '\\', 'u', '0', '0', '3', 'e'})

func init() { phiguard.Register(fNote, phiguard.P1) }

const (
	tenantA = "11111111-1111-4111-8111-111111111111"
	userA   = "33333333-3333-4333-8333-333333333333"
	userB   = "44444444-4444-4444-8444-444444444444"
)

type pol struct{}

func (pol) Policy(_ context.Context, id string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: id, Switches: switches.Defaults()}}, nil
}

type aud struct{}

func (aud) Record(context.Context, audit.Event) error { return nil }

type be struct{ reply string }

func (be) Name() string                 { return "fake" }
func (be) Ceiling() phiguard.Class      { return phiguard.P1 }
func (be) Model() (string, string)      { return "SYNTH", strings.Repeat("c", 64) }
func (be) Health(context.Context) error { return nil }
func (b be) Complete(context.Context, ai.Prompt) (ai.Output, ai.Usage, error) {
	return ai.Output{Content: b.reply}, ai.Usage{}, nil
}

func service(t *testing.T, backend ai.Backend, set map[string]string) *ai.Service {
	t.Helper()
	reg := ai.NewRegistry()
	err := reg.Add(ai.Action{ID: "synthmod.summary", Module: "synthmod", Title: "SYNTH summary", Roles: []authz.Role{authz.RoleClinician},
		Fields: []string{fNote}, MaxClass: phiguard.P1, Instructions: "Summarise.", Output: ai.OutputText, MaxChars: 100,
		MaxInputChars: 1000, Input: func(context.Context, authz.Actor, string) ([]ai.Part, error) {
			return []ai.Part{{Field: fNote, Label: "Note", Text: "SYNTH note"}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	svc, err := ai.New(ai.Deps{Registry: reg, Store: ai.NewMemoryStore(), Policies: pol{}, Auditor: aud{}, FieldKey: key,
		Backend: backend, Settings: setReader(set)})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

type setReader map[string]string

func (s setReader) Get(_ context.Context, _, k string) (string, error) {
	if v, ok := s[k]; ok {
		return v, nil
	}
	return "", context.Canceled
}

var (
	clinician = authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleClinician, MFAVerified: true}
	other     = authz.Actor{TenantID: tenantA, UserID: userB, Role: authz.RoleClinician, MFAVerified: true}
	frontDesk = authz.Actor{TenantID: tenantA, UserID: userB, Role: authz.RoleFrontDesk, MFAVerified: true}
)

func routes(d Deps) map[string]apihttp.Handler {
	out := map[string]apihttp.Handler{}
	for _, r := range Routes(d) {
		if r.MaxBody != 0 {
			panic("a route sets its own body limit")
		}
		out[r.Pattern] = r.Handler
	}
	return out
}

func call(h apihttp.Handler, method, target, body, id string, a authz.Actor) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if id != "" {
		r.SetPathValue("id", id)
	}
	w := httptest.NewRecorder()
	h(w, r, a)
	return w
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var v map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || len(v) != 1 {
		t.Fatalf("body %q", w.Body.String())
	}
	return v["error"]
}

func TestRoutesAndCodes(t *testing.T) {
	svc := service(t, be{reply: "SYNTH <b>suggestion</b>"}, map[string]string{ai.SettingMaxPerUserPerHour: "2"})
	rs := routes(Deps{AI: svc})
	if len(rs) != 4 {
		t.Fatalf("%d routes", len(rs))
	}
	w := call(rs["GET /v1/ai/actions"], http.MethodGet, "/v1/ai/actions?module=synthmod", "", "", clinician)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) || !strings.Contains(w.Body.String(), `"id":"synthmod.summary"`) {
		t.Fatalf("actions %d %s", w.Code, w.Body.String())
	}
	w = call(rs["GET /v1/ai/actions"], http.MethodGet, "/v1/ai/actions", "", "", frontDesk)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"actions":[]`) {
		t.Fatalf("front desk actions %d %s", w.Code, w.Body.String())
	}
	post := rs["POST /v1/ai/suggestions"]
	w = call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"SYNTH-1"}`, "", clinician)
	if w.Code != http.StatusAccepted {
		t.Fatalf("request %d %s", w.Code, w.Body.String())
	}
	var resp struct{ Suggestion ai.Suggestion }
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	id := resp.Suggestion.ID
	if resp.Suggestion.Status != ai.StatusQueued || id == "" {
		t.Fatalf("suggestion %+v", resp.Suggestion)
	}
	svc.Drain(context.Background())
	get := rs["GET /v1/ai/suggestions/{id}"]
	w = call(get, http.MethodGet, "/", "", id, clinician)
	if w.Code != 200 || !strings.Contains(w.Body.String(), escapedB) || strings.Contains(w.Body.String(), "<b>") {
		t.Fatalf("get %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable")
	}
	cases := []struct {
		name   string
		w      *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"other reads", call(get, http.MethodGet, "/", "", id, other), 404, "not_found"},
		{"bad id", call(get, http.MethodGet, "/", "", "nope", clinician), 404, "not_found"},
		{"unknown action", call(post, http.MethodPost, "/", `{"action_id":"synthmod.nope","subject_id":"S"}`, "", clinician), 404, "not_found"},
		{"forbidden role", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"S"}`, "", frontDesk), 404, "not_found"},
		{"disabled", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"S"}`, "", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleClinician, Disabled: true}), 404, "not_found"},
		{"content field", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"S","text":"SYNTH"}`, "", clinician), 400, "invalid"},
		{"no subject", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary"}`, "", clinician), 400, "invalid"},
		{"limit", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"S"}`, "", clinician), 0, ""},
		{"over limit", call(post, http.MethodPost, "/", `{"action_id":"synthmod.summary","subject_id":"S"}`, "", clinician), 429, "limit"},
		{"bad decision", call(rs["POST /v1/ai/suggestions/{id}/decision"], http.MethodPost, "/", `{"decision":"apply"}`, id, clinician), 400, "invalid"},
		{"other decides", call(rs["POST /v1/ai/suggestions/{id}/decision"], http.MethodPost, "/", `{"decision":"used"}`, id, other), 404, "not_found"},
		{"decide", call(rs["POST /v1/ai/suggestions/{id}/decision"], http.MethodPost, "/", `{"decision":"edited"}`, id, clinician), 204, ""},
		{"no session", call(get, http.MethodGet, "/", "", id, authz.Actor{TenantID: tenantA}), 401, "unauthenticated"},
	}
	for _, c := range cases {
		if c.status == 0 {
			continue
		}
		if c.w.Code != c.status || (c.code != "" && errCode(t, c.w) != c.code) {
			t.Errorf("%s: %d %s", c.name, c.w.Code, c.w.Body.String())
		}
	}
}

func TestStatusOf(t *testing.T) {
	for code, want := range map[phiguard.Code]int{
		ai.CodeBusy: 429, ai.CodeLimit: 429, ai.CodeUnavailable: 503, phiguard.ErrForbidden: 404, phiguard.ErrNotFound: 404,
		ai.CodeTooLarge: 413, ai.CodeClass: 422, phiguard.ErrInvalid: 400, phiguard.ErrInternal: 500, "SYNTH-other": 500,
	} {
		got, c := StatusOf(code)
		if got != want || (want == 500 && c != phiguard.ErrInternal) || (code == phiguard.ErrForbidden && c != phiguard.ErrNotFound) {
			t.Errorf("%s -> %d %s", code, got, c)
		}
	}
}

// With no endpoint configured, the module stays wired: actions answers
// available false, and the suggestion routes answer 503 unavailable.
func TestNoEndpointIs503(t *testing.T) {
	rs := routes(Deps{AI: service(t, nil, nil)})
	w := call(rs["GET /v1/ai/actions"], http.MethodGet, "/", "", "", clinician)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatalf("actions %d %s", w.Code, w.Body.String())
	}
	for _, c := range []struct{ pattern, body, id string }{
		{"POST /v1/ai/suggestions", `{"action_id":"synthmod.summary","subject_id":"S"}`, ""},
		{"GET /v1/ai/suggestions/{id}", "", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"},
		{"POST /v1/ai/suggestions/{id}/decision", `{"decision":"used"}`, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"},
	} {
		w := call(rs[c.pattern], http.MethodPost, "/", c.body, c.id, clinician)
		if w.Code != 503 || errCode(t, w) != "unavailable" {
			t.Errorf("%s: %d %s", c.pattern, w.Code, w.Body.String())
		}
	}
	// No service at all: every route 503.
	for p, h := range routes(Deps{}) {
		if w := call(h, http.MethodGet, "/", "", "", clinician); w.Code != 503 {
			t.Errorf("%s without a service: %d", p, w.Code)
		}
	}
}
