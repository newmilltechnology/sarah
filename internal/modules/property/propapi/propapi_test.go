package propapi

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
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/switches"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthDesk   = "7e7e7e7e-0000-4000-8000-0000000000f1"
	synthTech   = "7e7e7e7e-0000-4000-8000-0000000000e1"
)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type config struct{}

func (config) Config(ctx context.Context, tenantID string) (property.Config, error) {
	c := property.DefaultConfig()
	c.Enabled = true
	return c, nil
}

var (
	admin = authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
	desk  = authz.Actor{TenantID: synthTenant, UserID: synthDesk, Role: authz.RoleFrontDesk, MFAVerified: true}
)

// harness mounts the routes the way the core does: a mux with each pattern,
// and the caller fixed per request.
type harness struct {
	t     *testing.T
	mux   *http.ServeMux
	as    authz.Actor
	store *propsvc.MemoryStore
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store := propsvc.NewMemoryStore()
	svc, err := propsvc.NewService(store, policies{}, audit.NewWriter(audit.NewMemoryStore()), fakeproc.New(), config{},
		func() time.Time { return time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, mux: http.NewServeMux(), as: admin, store: store}
	for _, rt := range Routes(svc) {
		handler := rt.Handler
		h.mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { handler(w, r, h.as) })
	}
	return h
}

func (h *harness) do(method, path, body string, out any) int {
	h.t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store" && rec.Code != http.StatusNoContent {
		h.t.Errorf("%s %s: Cache-Control %q", method, path, rec.Header().Get("Cache-Control"))
	}
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	if rec.Code >= 400 && !strings.Contains(rec.Body.String(), `"error"`) {
		h.t.Errorf("%s %s: error body %q", method, path, rec.Body.String())
	}
	return rec.Code
}

func TestPropertyFlowOverHTTP(t *testing.T) {
	h := newHarness(t)
	var p PropertyJSON
	if c := h.do("POST", "/v1/property/properties", `{"name":"SYNTH Court","street":"1 Example Way","city":"Testville","kind":"residential"}`, &p); c != 201 {
		t.Fatalf("create property %d", c)
	}
	if c := h.do("POST", "/v1/property/properties", `{"name":"SYNTH","street":"x","city":"y","kind":"residential","extra":1}`, nil); c != 400 {
		t.Errorf("unknown field %d", c)
	}
	var u UnitJSON
	if c := h.do("POST", "/v1/property/properties/"+p.ID+"/units", `{"label":"2B","bedrooms":2,"bathrooms":1,"market_rent_cents":150000,"status":"vacant"}`, &u); c != 201 {
		t.Fatalf("create unit %d", c)
	}
	var got PropertyWithUnits
	if c := h.do("GET", "/v1/property/properties/"+p.ID, "", &got); c != 200 || len(got.Units) != 1 {
		t.Fatalf("get property %d %+v", c, got)
	}
	if c := h.do("GET", "/v1/property/properties/not-a-uuid", "", nil); c != 404 {
		t.Errorf("bad id %d", c)
	}

	// Request flow: pending, approve to a vendor, decline another.
	var v VendorJSON
	if c := h.do("POST", "/v1/property/vendors", `{"name":"SYNTH Pipes Co","trade":"plumbing"}`, &v); c != 201 {
		t.Fatalf("create vendor %d", c)
	}
	var q RequestJSON
	if c := h.do("POST", "/v1/property/requests", `{"unit_id":"`+u.ID+`","category":"plumbing","priority":"normal","summary":"SYNTH drip"}`, &q); c != 201 || q.Status != "pending" {
		t.Fatalf("open request %d %+v", c, q)
	}
	h.as = desk
	if c := h.do("POST", "/v1/property/requests/"+q.ID+"/approve", `{"vendor_id":"`+v.ID+`"}`, nil); c != 403 {
		t.Errorf("front desk approved %d", c)
	}
	h.as = admin
	if c := h.do("POST", "/v1/property/requests/"+q.ID+"/approve", `{"vendor_id":"`+v.ID+`"}`, &q); c != 200 || q.Status != "open" || q.AssigneeVendorID != v.ID {
		t.Fatalf("approve %d %+v", c, q)
	}
	h.store.AddStaff(synthTenant, synthTech)
	if c := h.do("POST", "/v1/property/requests/"+q.ID+"/assign", `{"user_id":"`+synthTech+`"}`, &q); c != 200 || q.AssigneeUserID != synthTech {
		t.Fatalf("assign %d %+v", c, q)
	}
	if c := h.do("POST", "/v1/property/requests/"+q.ID+"/move", `{"to":"scheduled","scheduled_for":"2026-11-23"}`, &q); c != 200 || q.ScheduledFor != "2026-11-23" {
		t.Fatalf("schedule %d %+v", c, q)
	}
	var d RequestJSON
	h.do("POST", "/v1/property/requests", `{"unit_id":"`+u.ID+`","category":"pest","priority":"low","summary":"SYNTH ants"}`, &d)
	if c := h.do("POST", "/v1/property/requests/"+d.ID+"/decline", `{"reason":"SYNTH resident to handle"}`, &d); c != 200 || d.Status != "declined" {
		t.Fatalf("decline %d %+v", c, d)
	}
	var e RequestJSON
	if c := h.do("POST", "/v1/property/requests", `{"unit_id":"`+u.ID+`","category":"plumbing","priority":"urgent","summary":"SYNTH flood","emergency":true}`, &e); c != 201 || e.Status != "open" || !e.Emergency {
		t.Fatalf("emergency %d %+v", c, e)
	}
	var open []RequestJSON
	if c := h.do("GET", "/v1/property/requests?open=1", "", &open); c != 200 || len(open) != 2 {
		t.Errorf("open list %d %d", c, len(open))
	}
	if c := h.do("GET", "/v1/property/requests?open=yes", "", nil); c != 400 {
		t.Errorf("bad open flag %d", c)
	}

	// Payments: cash or check only here.
	var res ResidentJSON
	h.do("POST", "/v1/property/residents", `{"first_name":"SYNTH Ada","last_name":"Example"}`, &res)
	var l LeaseJSON
	if c := h.do("POST", "/v1/property/leases", `{"unit_id":"`+u.ID+`","resident_ids":["`+res.ID+`"],"start":"2026-12-01","rent_cents":150000,"deposit_cents":0,"due_day":1}`, &l); c != 201 {
		t.Fatalf("lease %d", c)
	}
	h.do("POST", "/v1/property/leases/"+l.ID+"/activate", `{}`, nil)
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/payments", `{"amount_cents":100,"method":"card"}`, nil); c != 400 {
		t.Errorf("card accepted %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/payments", `{"amount_cents":150000,"method":"check"}`, nil); c != 201 {
		t.Errorf("check payment %d", c)
	}
	var led LedgerJSON
	if c := h.do("GET", "/v1/property/leases/"+l.ID+"/ledger", "", &led); c != 200 || len(led.Payments) != 1 || led.BalanceCents != -150000 {
		t.Errorf("ledger %d %+v", c, led)
	}
}

// Every route sits under /v1/property/ with a method, so the core accepts it.
func TestRoutePatterns(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Routes(nil) {
		method, path, ok := strings.Cut(r.Pattern, " ")
		if !ok || (method != "GET" && method != "POST") || !strings.HasPrefix(path, "/v1/property/") || r.Handler == nil {
			t.Errorf("route %q", r.Pattern)
		}
		if seen[r.Pattern] {
			t.Errorf("route %q twice", r.Pattern)
		}
		seen[r.Pattern] = true
	}
}
