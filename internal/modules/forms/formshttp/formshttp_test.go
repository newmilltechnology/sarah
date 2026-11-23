package formshttp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/settings"
)

func TestRoutesStayUnderForms(t *testing.T) {
	if Routes(nil) != nil {
		t.Fatal("routes without a service")
	}
	svc := service(t)
	seen := map[string]bool{}
	for _, r := range Routes(svc) {
		parts := strings.SplitN(r.Pattern, " ", 2)
		if len(parts) != 2 || !strings.HasPrefix(parts[1], "/v1/forms/") || seen[r.Pattern] || r.Handler == nil {
			t.Errorf("route %q", r.Pattern)
		}
		seen[r.Pattern] = true
	}
}

func service(t *testing.T) *formsvc.Service {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	ok := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	owners := func(typ string) (formsvc.Owner, bool) {
		return formsvc.Owner{Exists: func(ctx context.Context, tenantID, id string) error { return nil }, MayRead: ok, MayWrite: ok},
			typ == "customer"
	}
	svc, err := formsvc.New(formsvc.Config{Store: formsvc.NewMemoryStore(), Owners: owners,
		Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		Writer:   audit.NewWriter(audit.NewMemoryStore()), FieldKey: key, Source: "test", Synthetic: true})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestFlowOverHTTP(t *testing.T) {
	svc := service(t)
	tenant, _ := ids.NewUUID()
	user, _ := ids.NewUUID()
	actor := authz.Actor{TenantID: tenant, UserID: user, Role: authz.RoleAdmin, MFAVerified: true}
	mux := http.NewServeMux()
	for _, r := range Routes(svc) {
		h := r.Handler
		mux.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, actor) })
	}
	call := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
		}
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	tid := call("POST", "/v1/forms/templates", map[string]string{"name": "SYNTH Consent"}, 201)["id"].(string)
	call("PUT", "/v1/forms/templates/"+tid+"/draft", map[string]any{"fields": []map[string]any{
		{"key": "full_name", "label": "Full name", "kind": "text", "required": true}},
		"signature": "one_signer", "statement": "SYNTH I agree."}, 204)
	call("PUT", "/v1/forms/templates/"+tid+"/draft", map[string]any{"fields": []any{}, "signature": "none"}, 400)
	call("PUT", "/v1/forms/templates/"+tid+"/draft", map[string]any{"fields": []any{}, "signature": "none", "extra": 1}, 400)
	ver := call("POST", "/v1/forms/templates/"+tid+"/publish", nil, 201)["version"].(map[string]any)
	vid := ver["id"].(string)
	rid := call("POST", "/v1/forms/responses", map[string]string{"version_id": vid, "owner_type": "customer", "owner_id": "SYNTH-1"}, 201)["id"].(string)
	call("POST", "/v1/forms/responses", map[string]string{"version_id": vid, "owner_type": "lease", "owner_id": "SYNTH-1"}, 404)
	bad := call("POST", "/v1/forms/responses/"+rid+"/submit", nil, 400)
	if bad["field"] != "full_name" || bad["problem"] != forms.ProblemRequired || bad["error"] != "invalid" {
		t.Fatalf("answer problem body %v", bad)
	}
	call("PUT", "/v1/forms/responses/"+rid+"/answers", map[string]any{"answers": map[string]string{"full_name": "SYNTH Avery"}}, 204)
	call("POST", "/v1/forms/responses/"+rid+"/submit", nil, 204)
	sig := call("POST", "/v1/forms/responses/"+rid+"/sign", map[string]any{"kind": "typed", "typed_name": "SYNTH Avery",
		"consent": true, "signer_kind": "staff"}, 201)["signature"].(map[string]any)
	if len(sig["document_sha256"].(string)) != 64 || sig["mark"] != nil {
		t.Fatalf("sign body %v", sig)
	}
	got := call("GET", "/v1/forms/responses/"+rid, nil, 200)
	if got["answers"].(map[string]any)["full_name"] != "SYNTH Avery" || got["response"].(map[string]any)["status"] != "signed" {
		t.Fatalf("get body %v", got)
	}
	if terms := call("GET", "/v1/forms/sign-terms", nil, 200); terms["consent_text"] != forms.DefaultConsentText || terms["typed"] != true {
		t.Fatalf("sign terms %v", terms)
	}
	if v := call("GET", "/v1/forms/responses/"+rid+"/verify", nil, 200); v["match"] != true {
		t.Fatalf("verify %v", v)
	}
	list := call("GET", "/v1/forms/responses?owner_type=customer&owner_id=SYNTH-1", nil, 200)["responses"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["answers"] != nil {
		t.Fatalf("list %v", list)
	}
	call("GET", "/v1/forms/responses?owner_type=customer", nil, 400)
	call("POST", "/v1/forms/responses/"+rid+"/void", map[string]string{"reason": "withdrawn"}, 204)
	call("GET", "/v1/forms/responses/not-a-uuid", nil, 404)
	call("GET", "/v1/forms/templates", nil, 200)
	call("POST", "/v1/forms/templates/"+tid+"/retire", nil, 204)
}
