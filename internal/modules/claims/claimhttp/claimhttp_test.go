package claimhttp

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
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/claimsvc"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// No database: the real claims service over the in-memory store, audit and
// settings, with the production stance on 837 parties (none supplied).

const (
	tenant      = claimfixtures.TenantID
	otherTenant = claimfixtures.OtherTenant
	adminID     = "5e000000-0000-4000-8000-0000000000f1"
	offClinID   = "5e000000-0000-4000-8000-0000000000f2"
	deskID      = "5e000000-0000-4000-8000-0000000000f3"
	remitID     = "5e000000-0000-4000-8000-0000000000a9"
)

var ctx = context.Background()

type team struct{}

func (team) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return tenantID == tenant && clinicianUserID == claimfixtures.Clinician && clientRef == claimfixtures.ClientID
}

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

// noParties is what the build wires today.
type noParties struct{}

func (noParties) Batch(context.Context, string) (x837.Batch, error) {
	return x837.Batch{}, claimsvc.ErrPartiesUnavailable
}

func (noParties) Item(context.Context, string, claims.Claim) (x837.Item, error) {
	return x837.Item{}, claimsvc.ErrPartiesUnavailable
}

type env struct {
	svc   *claimsvc.Service
	store *claimstore.MemoryStore
	fake  *fakech.Fake
}

func newEnv(t *testing.T) *env {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(claims.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	for _, tn := range []string{tenant, otherTenant} {
		if err := set.Set(ctx, tn, claims.SettingEnabled, "true", adminID, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	store := claimstore.NewMemoryStore()
	fake := fakech.New(fakech.Options{})
	n := 0
	svc, err := claimsvc.New(claimsvc.Deps{
		Store: store, Policies: policies{}, Writer: audit.NewWriter(audit.NewMemoryStore()), Settings: set,
		Providers: map[string]clearinghouse.Provider{claims.ClearinghouseFake: fake}, Parties: noParties{},
		Now: func() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			n++
			return "5e9" + strings.Repeat("0", 4) + string(rune('0'+n%10)) + "-0000-4000-8000-000000000000", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{svc: svc, store: store, fake: fake}
	e.seed(t)
	return e
}

// seed writes tenant A's payer, its self and dependent coverage, a draft
// claim and a remittance.
func (e *env) seed(t *testing.T) {
	t.Helper()
	if err := e.store.PutPayer(ctx, claimfixtures.Payer()); err != nil {
		t.Fatal(err)
	}
	if err := e.store.PutCoverage(ctx, claimfixtures.DependentCoverage()); err != nil {
		t.Fatal(err)
	}
	if err := e.store.PutCoverage(ctx, claimfixtures.Coverage()); err != nil {
		t.Fatal(err)
	}
	c := claimfixtures.Claim()
	if err := e.store.InsertClaim(ctx, c); err != nil {
		t.Fatal(err)
	}
	r := claims.Remittance{ID: remitID, TenantID: tenant, ClaimRef: c.ID, PayerClaimControlNumber: "SYNTHPCN000001",
		StatusCode: "1", ChargeCents: c.TotalCents, PaidCents: 10000, PatientRespCents: 2000,
		ReceivedAt: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC), Synthetic: true}
	if err := e.store.InsertRemittance(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func actor(tenantID string, role authz.Role, id string) authz.Actor {
	return authz.Actor{TenantID: tenantID, UserID: id, Role: role, MFAVerified: true}
}

var actors = map[string]authz.Actor{
	"admin":              actor(tenant, authz.RoleAdmin, adminID),
	"clinician on team":  actor(tenant, authz.RoleClinician, claimfixtures.Clinician),
	"clinician off team": actor(tenant, authz.RoleClinician, offClinID),
	"front desk":         actor(tenant, authz.RoleFrontDesk, deskID),
	"other tenant":       actor(otherTenant, authz.RoleAdmin, adminID),
}

// mux mounts the routes as the server would, for one signed-in caller.
func (e *env) mux(a authz.Actor) *http.ServeMux {
	m := http.NewServeMux()
	for _, r := range Routes(Deps{Claims: e.svc}) {
		h := r.Handler
		m.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, a) })
	}
	return m
}

func (e *env) do(a authz.Actor, method, path string, body any) *httptest.ResponseRecorder {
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
	w := httptest.NewRecorder()
	e.mux(a).ServeHTTP(w, req)
	return w
}

func claimBodyFromFixture() claimBody {
	c := claimfixtures.Claim()
	j := claimToJSON(c)
	return claimBody{ClientID: c.ClientRef, Rendering: j.Rendering, Billing: j.Billing, PayerRef: c.PayerRef,
		MemberID: c.MemberID, Relationship: string(c.Relationship), Diagnoses: c.Diagnoses, Lines: j.Lines,
		Frequency: string(c.Frequency)}
}

type routeCase struct {
	name   string
	method string
	path   string
	body   func() any
	before func(e *env)
}

var (
	claimPath  = "/v1/claims/" + claimfixtures.ClaimID
	clientPath = "/v1/claims/clients/" + claimfixtures.ClientID
	cases      = []routeCase{
		{name: "list payers", method: "GET", path: "/v1/claims/payers"},
		{name: "create payer", method: "POST", path: "/v1/claims/payers",
			body: func() any { return payerBody{Name: "SYNTH SECOND PLAN", PayerID: "SYNTH02"} }},
		{name: "list coverage", method: "GET", path: clientPath + "/coverage"},
		{name: "create coverage", method: "POST", path: clientPath + "/coverage",
			body: func() any {
				return coverageBody{PayerRef: claimfixtures.PayerRef, MemberID: "SYNTHM0002", Relationship: "self",
					Priority: "secondary", EffectiveFrom: "2026-02-01"}
			}},
		{name: "create dependent coverage", method: "POST", path: clientPath + "/coverage",
			body: func() any { return dependentBody() }},
		{name: "end coverage", method: "POST", path: clientPath + "/coverage/" + claimfixtures.CoverageID + "/end",
			body: func() any { return endBody{LastDay: "2026-12-31"} }},
		{name: "list claims", method: "GET", path: clientPath + "/claims"},
		{name: "create claim", method: "POST", path: "/v1/claims", body: func() any { return claimBodyFromFixture() }},
		{name: "get claim", method: "GET", path: claimPath},
		{name: "update claim", method: "PUT", path: claimPath, body: func() any {
			b := claimBodyFromFixture()
			b.MemberID = "SYNTHM0003"
			return b
		}},
		{name: "mark ready", method: "POST", path: claimPath + "/ready", body: func() any { return readyBody{Ready: true} }},
		{name: "submit", method: "POST", path: "/v1/claims/submit",
			body: func() any { return submitBody{ClaimIDs: []string{claimfixtures.ClaimID}} },
			before: func(e *env) {
				_, _ = e.store.SetStatus(ctx, tenant, claimfixtures.ClaimID, claims.StatusDraft, claims.StatusReady, time.Now())
			}},
		{name: "list remittances", method: "GET", path: claimPath + "/remittances"},
	}
)

// The status each role gets on each route. Hidden objects answer 404 so a
// refusal does not confirm a record exists; an action refused outright is
// 403. The other tenant's admin acts in its own clinic, where tenant A's
// records do not exist.
var want = map[string]map[string]int{
	"admin": {"list payers": 200, "create payer": 201, "list coverage": 200, "create coverage": 201, "create dependent coverage": 201, "end coverage": 200,
		"list claims": 200, "create claim": 201, "get claim": 200, "update claim": 200, "mark ready": 204,
		"submit": 503, "list remittances": 200},
	"clinician on team": {"list payers": 403, "create payer": 403, "list coverage": 200, "create coverage": 403, "create dependent coverage": 403,
		"end coverage": 404, "list claims": 200, "create claim": 403, "get claim": 200, "update claim": 404,
		"mark ready": 404, "submit": 404, "list remittances": 200},
	"clinician off team": {"list payers": 403, "create payer": 403, "list coverage": 404, "create coverage": 403, "create dependent coverage": 403,
		"end coverage": 404, "list claims": 404, "create claim": 403, "get claim": 404, "update claim": 404,
		"mark ready": 404, "submit": 404, "list remittances": 404},
	"front desk": {"list payers": 403, "create payer": 403, "list coverage": 404, "create coverage": 403, "create dependent coverage": 403,
		"end coverage": 404, "list claims": 404, "create claim": 403, "get claim": 404, "update claim": 404,
		"mark ready": 404, "submit": 404, "list remittances": 404},
	"other tenant": {"list payers": 200, "create payer": 201, "list coverage": 200, "create coverage": 400, "create dependent coverage": 400,
		"end coverage": 404, "list claims": 200, "create claim": 400, "get claim": 404, "update claim": 404,
		"mark ready": 404, "submit": 404, "list remittances": 404},
}

// tenantAValues are values of tenant A's records that must never reach a
// caller who may not see them.
var tenantAValues = []string{claimfixtures.ClaimID, claimfixtures.CoverageID, claimfixtures.PayerRef,
	claimfixtures.MemberID, claimfixtures.PayerName, "F41.1", "90837", remitID, claimfixtures.DependentCoverageID,
	"SYNTHPARENT", "RILEY", "UNIT 3", "1984-07-09"}

func TestRoutesPerRole(t *testing.T) {
	for role, a := range actors {
		for _, c := range cases {
			e := newEnv(t)
			if c.before != nil {
				c.before(e)
			}
			var body any
			if c.body != nil {
				body = c.body()
			}
			w := e.do(a, c.method, c.path, body)
			if got, wnt := w.Code, want[role][c.name]; got != wnt {
				t.Errorf("%s %s = %d %s, want %d", role, c.name, got, w.Body.String(), wnt)
				continue
			}
			out := w.Body.String()
			if w.Code >= 400 {
				var e map[string]string
				if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || len(e) != 1 || e["error"] == "" {
					t.Errorf("%s %s: error body %q is not a code alone", role, c.name, out)
				}
			}
			if w.Code >= 400 || role == "other tenant" || role == "clinician off team" || role == "front desk" {
				for _, v := range tenantAValues {
					if strings.Contains(out, v) {
						t.Errorf("%s %s: answer carries a tenant A value", role, c.name)
					}
				}
			}
		}
	}
}

// Submit fails closed: the build supplies no 837 parties, so nothing is
// sent, the claim stays ready, and the answer is its own code.
func TestSubmitFailsClosed(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.SetStatus(ctx, tenant, claimfixtures.ClaimID, claims.StatusDraft, claims.StatusReady, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := e.do(actors["admin"], "POST", "/v1/claims/submit", submitBody{ClaimIDs: []string{claimfixtures.ClaimID}})
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"claims_not_configured"`) {
		t.Fatalf("submit = %d %s", w.Code, w.Body.String())
	}
	if c, _, _ := e.store.GetClaim(ctx, tenant, claimfixtures.ClaimID); c.Status != claims.StatusReady {
		t.Fatalf("claim moved to %s", c.Status)
	}
	if files, _ := e.fake.Acknowledgements(ctx, tenant); len(files) != 0 {
		t.Fatal("the clearinghouse got something")
	}
}

// What an admin's calls do, read back.
func TestAdminWalk(t *testing.T) {
	e := newEnv(t)
	admin := actors["admin"]

	w := e.do(admin, "GET", "/v1/claims/payers", nil)
	var payers []payerJSON
	if err := json.Unmarshal(w.Body.Bytes(), &payers); err != nil || len(payers) != 1 || payers[0].ID != claimfixtures.PayerRef {
		t.Fatalf("payers %s", w.Body.String())
	}

	w = e.do(admin, "POST", clientPath+"/coverage/"+claimfixtures.CoverageID+"/end", endBody{LastDay: "2026-12-31"})
	var cov coverageJSON
	if err := json.Unmarshal(w.Body.Bytes(), &cov); err != nil || cov.EffectiveTo == nil || *cov.EffectiveTo != "2026-12-31" {
		t.Fatalf("end coverage %s", w.Body.String())
	}
	if w := e.do(admin, "POST", clientPath+"/coverage/"+claimfixtures.CoverageID+"/end", endBody{LastDay: "2025-12-31"}); w.Code != 400 {
		t.Fatalf("end before start = %d", w.Code)
	}

	w = e.do(admin, "POST", "/v1/claims", claimBodyFromFixture())
	var created claimJSON
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Status != "draft" || created.TotalCents != 17550 ||
		created.ID == claimfixtures.ClaimID || created.PayerID != claimfixtures.PayerID {
		t.Fatalf("create claim %d %s", w.Code, w.Body.String())
	}

	if w := e.do(admin, "POST", claimPath+"/ready", readyBody{Ready: true}); w.Code != 204 {
		t.Fatalf("ready = %d", w.Code)
	}
	if w := e.do(admin, "PUT", claimPath, claimBodyFromFixture()); w.Code != 400 {
		t.Fatalf("update of a ready claim = %d", w.Code)
	}

	w = e.do(admin, "GET", claimPath+"/remittances", nil)
	var remits []remitJSON
	if err := json.Unmarshal(w.Body.Bytes(), &remits); err != nil || len(remits) != 1 || remits[0].PaidCents != 10000 {
		t.Fatalf("remittances %s", w.Body.String())
	}
}

func TestBadInput(t *testing.T) {
	e := newEnv(t)
	admin := actors["admin"]
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/v1/claims/SYNTH-not-a-uuid", "", 404},
		{"GET", "/v1/claims/clients/SYNTH-not-a-uuid/claims", "", 404},
		{"POST", clientPath + "/coverage/SYNTH-x/end", `{"last_day":"2026-12-31"}`, 404},
		{"POST", "/v1/claims/payers", `{"name":"SYNTH","payer_id":"S1","extra":1}`, 400},
		{"POST", clientPath + "/coverage", `{"payer_ref":"` + claimfixtures.PayerRef + `","member_id":"M","relationship":"self","priority":"primary","effective_from":"11/02/2026"}`, 400},
		{"POST", "/v1/claims/submit", `{"claim_ids":["SYNTH"]}`, 400},
		{"POST", "/v1/claims/submit", `{"claim_ids":[]}`, 400},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.mux(admin).ServeHTTP(w, req)
		if w.Code != c.code {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.path, w.Code, w.Body.String(), c.code)
		}
	}
}

// The routes are allowed module routes and mount on the server together.
func TestRoutesMount(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no service, %d routes", len(got))
	}
	e := newEnv(t)
	rs := Routes(Deps{Claims: e.svc})
	if len(rs) != 12 {
		t.Fatalf("%d routes", len(rs))
	}
	var mods []server.ModuleRoute
	for _, r := range rs {
		if r.Handler == nil || r.MaxBody < 0 || r.MaxBody > ClaimBodyBytes {
			t.Errorf("route %q", r.Pattern)
		}
		mods = append(mods, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler, MaxBody: r.MaxBody})
	}
	server.New(server.Deps{Data: server.DataDeps{Modules: mods}})
}

// The Good Faith Estimates module gets ClaimsWillBeFiled alone.
func TestFilingIsNarrow(t *testing.T) {
	e := newEnv(t)
	f := e.svc.Filing()
	if _, ok := f.(*claimsvc.Service); ok {
		t.Fatal("Filing is the service")
	}
	yes, err := f.ClaimsWillBeFiled(ctx, tenant, actors["admin"], claimfixtures.ClientID)
	if err != nil || !yes {
		t.Fatalf("ClaimsWillBeFiled = %v %v", yes, err)
	}
	if _, err := f.ClaimsWillBeFiled(ctx, tenant, actors["front desk"], claimfixtures.ClientID); phiguard.ClientOf(err).Code != phiguard.ErrNotFound {
		t.Fatalf("front desk: %v", err)
	}
}

// dependentBody is a coverage on which the client is the subscriber's child,
// with the fixtures' subscriber.
func dependentBody() coverageBody {
	dob := "1984-07-09"
	return coverageBody{PayerRef: claimfixtures.PayerRef, MemberID: "SYNTHM0004", Relationship: "child",
		Priority: "secondary", EffectiveFrom: "2026-02-01",
		Subscriber: &subscriberJSON{Family: "SYNTHPARENT", Given: "RILEY", Middle: "Q", Suffix: "JR", DateOfBirth: &dob,
			Sex: "F", Address: addressJSON{Line1: "2 SYNTH ST", Line2: "UNIT 3", City: "SYNTHVILLE", State: "MN", Zip: "55401"}}}
}

// The coverage routes take the subscriber on POST and give it back on GET
// to the callers whose P1 decision allows the list; the self coverage
// answers a null subscriber.
func TestCoverageSubscriberRoute(t *testing.T) {
	e := newEnv(t)
	admin := actors["admin"]
	w := e.do(admin, "POST", clientPath+"/coverage", dependentBody())
	var created apihttpID
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &created) != nil || created.ID == "" {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	want := dependentBody().Subscriber
	for _, role := range []string{"admin", "clinician on team"} {
		w := e.do(actors[role], "GET", clientPath+"/coverage", nil)
		var list []coverageJSON
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("%s list = %d %s", role, w.Code, w.Body.String())
		}
		found := map[string]coverageJSON{}
		for _, c := range list {
			found[c.ID] = c
		}
		got, ok := found[created.ID]
		if !ok || got.Subscriber == nil || got.Subscriber.DateOfBirth == nil || *got.Subscriber.DateOfBirth != *want.DateOfBirth {
			t.Fatalf("%s: created coverage = %+v", role, got)
		}
		g, wn := *got.Subscriber, *want
		g.DateOfBirth, wn.DateOfBirth = nil, nil
		if g != wn {
			t.Errorf("%s: subscriber = %+v, want %+v", role, g, wn)
		}
		if self := found[claimfixtures.CoverageID]; self.Subscriber != nil {
			t.Errorf("%s: self coverage has a subscriber", role)
		}
		if !strings.Contains(w.Body.String(), `"subscriber":null`) {
			t.Errorf("%s: self coverage does not answer a null subscriber", role)
		}
	}

	// A minimal block: no middle, suffix, second line or date of birth.
	min := dependentBody()
	min.Subscriber.Middle, min.Subscriber.Suffix, min.Subscriber.Address.Line2, min.Subscriber.DateOfBirth = "", "", "", nil
	if w := e.do(admin, "POST", clientPath+"/coverage", min); w.Code != 201 {
		t.Fatalf("minimal = %d %s", w.Code, w.Body.String())
	}

	for name, body := range map[string]func() any{
		"self with subscriber": func() any { b := dependentBody(); b.Relationship = "self"; return b },
		"child without":        func() any { b := dependentBody(); b.Subscriber = nil; return b },
		"no family name":       func() any { b := dependentBody(); b.Subscriber.Family = ""; return b },
		"no given name":        func() any { b := dependentBody(); b.Subscriber.Given = ""; return b },
		"bad sex":              func() any { b := dependentBody(); b.Subscriber.Sex = "X"; return b },
		"bad state":            func() any { b := dependentBody(); b.Subscriber.Address.State = "ZZ"; return b },
		"bad zip":              func() any { b := dependentBody(); b.Subscriber.Address.Zip = "55401-0000"; return b },
		"bad date of birth": func() any {
			b := dependentBody()
			d := "07/09/1984"
			b.Subscriber.DateOfBirth = &d
			return b
		},
		"unknown field": func() any {
			return json.RawMessage(`{"payer_ref":"` + claimfixtures.PayerRef + `","member_id":"SYNTHM0004","relationship":"child",` +
				`"priority":"secondary","effective_from":"2026-02-01","subscriber":{"family":"SYNTHPARENT","given":"RILEY",` +
				`"sex":"F","address":{"line1":"2 SYNTH ST","city":"SYNTHVILLE","state":"MN","zip":"55401"},"ssn":"x"}}`)
		},
	} {
		w := e.do(admin, "POST", clientPath+"/coverage", body())
		if w.Code != 400 {
			t.Errorf("%s = %d %s", name, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "SYNTH") {
			t.Errorf("%s: error carries a value", name)
		}
	}
}

type apihttpID struct {
	ID string `json:"id"`
}
