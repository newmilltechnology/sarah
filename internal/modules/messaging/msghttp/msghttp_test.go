package msghttp_test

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
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/modules/messaging/msghttp"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// Synthetic data only.

type pol struct{ tenant string }

func (p pol) PolicyFor(ctx context.Context, tenantID, userID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: p.tenant, HIPAACovered: true}}, nil
}

type custs map[string]bool

func (c custs) Visible(ctx context.Context, a authz.Actor, id string) (bool, error) {
	return c[id], nil
}

func uuid(t *testing.T) string {
	v, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

type env struct {
	mux    *http.ServeMux
	actor  authz.Actor
	tenant string
	cust   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{tenant: uuid(t), cust: uuid(t)}
	e.actor = authz.Actor{TenantID: e.tenant, UserID: uuid(t), Role: authz.RoleFrontDesk, MFAVerified: true}
	reg := settings.NewRegistry()
	if err := reg.Register(messaging.Settings()...); err != nil {
		t.Fatal(err)
	}
	svc, err := messaging.New(messaging.Deps{Store: messaging.NewMemoryStore(), Policies: pol{e.tenant},
		Customers: custs{e.cust: true}, Writer: audit.NewWriter(audit.NewMemoryStore()),
		Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		FieldKey: bytes.Repeat([]byte{9}, 32), Class: phiguard.P1, Synthetic: true,
		Clock: func() time.Time { return time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	e.mux = http.NewServeMux()
	for _, r := range msghttp.Routes(svc) {
		h, limit := r.Handler, r.MaxBody
		e.mux.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) {
			if limit > 0 {
				req.Body = http.MaxBytesReader(w, req.Body, limit)
			}
			h(w, req, e.actor)
		})
	}
	return e
}

func (e *env) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec.Code, out
}

func TestRoutesStayOutOfCoreSegments(t *testing.T) {
	if msghttp.Routes(nil) != nil {
		t.Fatal("routes without a service")
	}
	reserved := []string{"login", "mfa", "logout", "me", "admin", "keys", "staff", "enroll", "uploads"}
	svc, _ := messaging.New(messaging.Deps{Store: messaging.NewMemoryStore(), Policies: pol{}, Customers: custs{},
		Writer: audit.NewWriter(audit.NewMemoryStore()), FieldKey: bytes.Repeat([]byte{9}, 32), Class: phiguard.P1})
	for _, r := range msghttp.Routes(svc) {
		path := r.Pattern[strings.Index(r.Pattern, " ")+1:]
		if !strings.HasPrefix(path, "/v1/messaging/") {
			t.Fatalf("route %s outside /v1/messaging/", r.Pattern)
		}
		for _, s := range reserved {
			if strings.Contains(path, "/"+s+"/") || strings.HasSuffix(path, "/"+s) {
				t.Fatalf("route %s uses core segment %s", r.Pattern, s)
			}
		}
	}
}

func TestStaffFlowOverHTTP(t *testing.T) {
	e := newEnv(t)
	code, out := e.do(t, "POST", "/v1/messaging/conversations",
		`{"customer_id":"`+e.cust+`","subject":"SYNTH Forms","body":"SYNTH Your forms are ready.","attachments":[{"name":"SYNTH a.pdf","content_type":"application/pdf","size":10,"sha256":"`+strings.Repeat("a", 64)+`"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("start = %d %v", code, out)
	}
	conv := out["conversation"].(map[string]any)
	id := conv["id"].(string)
	ups := out["uploads"].([]any)
	if len(ups) != 1 || ups[0].(map[string]any)["module"] != "messaging" {
		t.Fatalf("uploads = %v", ups)
	}
	if code, _ := e.do(t, "POST", "/v1/messaging/conversations/"+id+"/messages", `{"body":"SYNTH Second."}`); code != http.StatusCreated {
		t.Fatalf("post = %d", code)
	}
	code, out = e.do(t, "GET", "/v1/messaging/conversations/"+id, "")
	if code != http.StatusOK || len(out["messages"].([]any)) != 2 {
		t.Fatalf("get = %d %v", code, out)
	}
	if code, _ := e.do(t, "POST", "/v1/messaging/conversations/"+id+"/read", `{"seq":2}`); code != http.StatusNoContent {
		t.Fatalf("read = %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/messaging/conversations/"+id+"/close", ""); code != http.StatusNoContent {
		t.Fatalf("close = %d", code)
	}
	code, out = e.do(t, "GET", "/v1/messaging/conversations?status=closed", "")
	if code != http.StatusOK || len(out["conversations"].([]any)) != 1 {
		t.Fatalf("list closed = %d %v", code, out)
	}
	if code, _ := e.do(t, "POST", "/v1/messaging/conversations/"+id+"/reopen", ""); code != http.StatusNoContent {
		t.Fatalf("reopen = %d", code)
	}
	code, out = e.do(t, "GET", "/v1/messaging/unread", "")
	if code != http.StatusOK || out["count"].(float64) != 0 {
		t.Fatalf("unread = %d %v", code, out)
	}
}

func TestErrorsAreCodesOnly(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/v1/messaging/conversations/not-a-uuid", "", http.StatusNotFound},
		{"GET", "/v1/messaging/conversations/" + uuid(t), "", http.StatusNotFound},
		{"POST", "/v1/messaging/conversations", `{"customer_id":"x"`, http.StatusBadRequest},
		{"POST", "/v1/messaging/conversations", `{"customer_id":"` + e.cust + `","subject":"SYNTH s","body":"SYNTH b","extra":1}`, http.StatusBadRequest},
		{"POST", "/v1/messaging/conversations", `{"customer_id":"` + uuid(t) + `","subject":"SYNTH s","body":"SYNTH b"}`, http.StatusNotFound},
		{"POST", "/v1/messaging/conversations", `{"customer_id":"` + e.cust + `","subject":"","body":"SYNTH b"}`, http.StatusBadRequest},
		{"POST", "/v1/messaging/conversations", `{"customer_id":"` + e.cust + `","subject":"SYNTH s","body":"` + strings.Repeat("b", msghttp.PostBodyBytes) + `"}`, http.StatusBadRequest},
	}
	for i, c := range cases {
		code, out := e.do(t, c.method, c.path, c.body)
		if code != c.want {
			t.Errorf("case %d: %d, want %d", i, code, c.want)
		}
		for k := range out {
			if k != "error" {
				t.Errorf("case %d: answer has %q", i, k)
			}
		}
	}
}
