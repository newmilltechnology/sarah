package propresident

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/switches"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type config struct{}

func (config) Config(ctx context.Context, tenantID string) (property.Config, error) {
	c := property.DefaultConfig()
	c.Enabled = true
	c.AfterHoursPhone = "+1 202 555 0199"
	return c, nil
}

var admin = authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// A resident sees their lease and balance, sends a repair request and an
// emergency, and is turned away with one plain message once moved out.
func TestResidentPages(t *testing.T) {
	ctx := context.Background()
	svc, err := propsvc.NewService(propsvc.NewMemoryStore(), policies{}, audit.NewWriter(audit.NewMemoryStore()), fakeproc.New(), config{},
		func() time.Time { return time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.CreateProperty(ctx, admin, propsvc.PropertyInput{Name: "SYNTH Court", Street: "1 Example Way", City: "Testville", Kind: property.Residential})
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateUnit(ctx, admin, p.ID, propsvc.UnitInput{Label: "2B", Status: property.Vacant, MarketRent: payments.Dollars(0)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.CreateResident(ctx, admin, propsvc.ResidentInput{FirstName: "SYNTH Ada", LastName: "Example", Email: "synth-ada@example.com", EmailOK: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := svc.CreateLease(ctx, admin, propsvc.LeaseInput{UnitID: u.ID, ResidentIDs: []string{res.ID}, Start: day(2026, 9, 15),
		Rent: payments.Dollars(150000), Deposit: payments.Dollars(150000)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ActivateLease(ctx, admin, l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddCharge(ctx, admin, l.ID, property.OtherFee, payments.Dollars(2500), day(2026, 11, 1)); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	who := propsvc.ResidentRef{TenantID: synthTenant, ResidentID: res.ID}
	for _, rt := range Routes(svc) {
		h := rt.Handler
		mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { h(w, r, who) })
	}
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		var body string
		if form != nil {
			body = form.Encode()
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	home := do("GET", Prefix+"home", nil)
	if home.Code != http.StatusOK || !strings.Contains(home.Body.String(), "unit 2B") || !strings.Contains(home.Body.String(), "You owe $25.00") {
		t.Fatalf("home %d %s", home.Code, home.Body.String())
	}
	if home.Header().Get("Cache-Control") != "no-store" {
		t.Error("home may be cached")
	}

	rec := do("POST", Prefix+"requests", url.Values{"unit_id": {u.ID}, "category": {"plumbing"}, "summary": {"SYNTH drip"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != Prefix+"requests?notice=opened" {
		t.Fatalf("open %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = do("POST", Prefix+"requests", url.Values{"unit_id": {u.ID}, "category": {"plumbing"}, "summary": {"SYNTH flood"}, "emergency": {"on"}})
	if rec.Header().Get("Location") != Prefix+"requests?notice=emergency" {
		t.Fatalf("emergency %s", rec.Header().Get("Location"))
	}
	rec = do("POST", Prefix+"requests", url.Values{"unit_id": {"7e7e7e7e-0000-4000-8000-00000000ffff"}, "category": {"plumbing"}, "summary": {"SYNTH x"}})
	if rec.Header().Get("Location") != Prefix+"requests?notice=invalid" {
		t.Fatalf("other unit %s", rec.Header().Get("Location"))
	}
	list := do("GET", Prefix+"requests?notice=opened", nil).Body.String()
	for _, want := range []string{"SYNTH drip", "Waiting for approval", "SYNTH flood", "Your request was sent", `href="tel:&#43;12025550199"`, "&#43;1 202 555 0199"} {
		if !strings.Contains(list, want) {
			t.Errorf("requests page lacks %q", want)
		}
	}
	if strings.Contains(do("GET", Prefix+"requests?notice=%3Cb%3E", nil).Body.String(), "<b>") {
		t.Error("notice text came from the address")
	}

	if _, err := svc.EndLease(ctx, admin, l.ID, day(2026, 11, 30)); err != nil {
		t.Fatal(err)
	}
	gone := do("GET", Prefix+"home", nil)
	if gone.Code != http.StatusForbidden || !strings.Contains(gone.Body.String(), "not active here") || strings.Contains(gone.Body.String(), "SYNTH Ada") {
		t.Fatalf("after move out %d %s", gone.Code, gone.Body.String())
	}
	if c := do("POST", Prefix+"requests", url.Values{"unit_id": {u.ID}, "category": {"plumbing"}, "summary": {"SYNTH late"}}).Code; c != http.StatusForbidden {
		t.Errorf("request after move out %d", c)
	}
}

func TestMoney(t *testing.T) {
	for c, want := range map[int64]string{0: "$0.00", 5: "$0.05", 150000: "$1,500.00", 123456789: "$1,234,567.89", -2500: "-$25.00"} {
		if got := money(c); got != want {
			t.Errorf("money(%d) = %s, want %s", c, got, want)
		}
	}
}
