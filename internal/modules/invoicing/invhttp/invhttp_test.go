package invhttp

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
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invsvc"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

const (
	synthTenant   = "5c5c5c5c-0000-4000-8000-000000000001"
	synthAdmin    = "5c5c5c5c-0000-4000-8000-0000000000a1"
	synthDesk     = "5c5c5c5c-0000-4000-8000-0000000000f1"
	synthCustomer = "5c5c5c5c-0000-4000-8000-0000000000d1"
)

var synthNow = time.Date(2026, 11, 23, 1, 30, 0, 0, time.UTC)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type payConfig struct{}

func (payConfig) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	c := payments.DefaultConfig()
	c.Enabled = true
	return c, nil
}

type noPrices struct{}

func (noPrices) BookingPrice(ctx context.Context, tenantID, typeID string) (payments.Money, bool, error) {
	return payments.Money{}, false, nil
}

type server struct {
	mux *http.ServeMux
	now time.Time
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{mux: http.NewServeMux(), now: synthNow}
	clock := func() time.Time { return s.now }
	w := audit.NewWriter(audit.NewMemoryStore())
	pay, err := paysvc.NewService(paysvc.NewMemoryStore(), policies{}, w, fakeproc.New(), payConfig{}, noPrices{}, clock)
	if err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(inv.Settings()...); err != nil {
		t.Fatal(err)
	}
	svc, err := invsvc.New(invsvc.Deps{Store: invsvc.NewMemoryStore(), Policies: policies{}, Writer: w, Charges: pay,
		Config: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range Routes(svc) {
		if !strings.HasPrefix(rt.Pattern[strings.Index(rt.Pattern, " ")+1:], "/v1/quotes") &&
			!strings.HasPrefix(rt.Pattern[strings.Index(rt.Pattern, " ")+1:], "/v1/invoices") {
			t.Fatalf("route outside the module's segments: %s", rt.Pattern)
		}
		h := rt.Handler
		s.mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) {
			role := authz.RoleFrontDesk
			user := synthDesk
			if r.Header.Get("X-Synth-Role") == "admin" {
				role, user = authz.RoleAdmin, synthAdmin
			}
			h(w, r, authz.Actor{TenantID: synthTenant, UserID: user, Role: role, MFAVerified: true})
		})
	}
	return s
}

func (s *server) do(t *testing.T, method, path, body string, admin bool) (int, map[string]json.RawMessage) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	if admin {
		r.Header.Set("X-Synth-Role", "admin")
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func field[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

const body = `{"customer_ref":"` + synthCustomer + `","title":"SYNTH work","lines":[
	{"description":"SYNTH consult","quantity_milli":1000,"unit_price_cents":16000},
	{"description":"SYNTH extra","quantity_milli":1500,"unit_price_cents":2000,"amount_cents":1}]}`

func TestQuoteFlowOverHTTP(t *testing.T) {
	s := newServer(t)
	code, out := s.do(t, "POST", "/v1/quotes", body, false)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	q := field[QuoteJSON](t, out["quote"])
	if q.Status != "draft" || q.TotalCents != 19000 || q.Lines[1].AmountCents != 3000 || q.Currency != "USD" {
		t.Fatalf("quote = %+v", q)
	}
	for _, step := range []string{"send", "accept"} {
		if code, out = s.do(t, "POST", "/v1/quotes/"+q.ID+"/"+step, "", false); code != http.StatusOK {
			t.Fatalf("%s = %d", step, code)
		}
	}
	q = field[QuoteJSON](t, out["quote"])
	if q.Status != "accepted" || q.Number != "Q-000001" || q.SentOn != "2026-11-23" || q.ExpiresOn != "2026-12-23" || q.AcceptedBy != synthDesk {
		t.Fatalf("accepted = %+v", q)
	}
	code, out = s.do(t, "POST", "/v1/quotes/"+q.ID+"/convert", "", false)
	if code != http.StatusCreated {
		t.Fatalf("convert = %d", code)
	}
	i := field[InvoiceJSON](t, out["invoice"])
	if code, _ = s.do(t, "POST", "/v1/quotes/"+q.ID+"/convert", "", false); code != http.StatusOK {
		t.Fatalf("second convert = %d", code)
	}
	if code, out = s.do(t, "POST", "/v1/invoices/"+i.ID+"/issue", "", false); code != http.StatusOK {
		t.Fatalf("issue = %d", code)
	}
	i = field[InvoiceJSON](t, out["invoice"])
	if i.Status != "issued" || i.Number != "INV-000001" || i.DueOn != "2026-12-23" || i.QuoteID != q.ID || i.ChargeID == "" {
		t.Fatalf("issued = %+v", i)
	}
	code, out = s.do(t, "GET", "/v1/invoices/"+i.ID+"/payment", "", false)
	if p := field[PaymentJSON](t, out["payment"]); code != http.StatusOK || p.State != "unpaid" || p.OutstandingCents != 19000 {
		t.Fatalf("payment = %d %+v", code, p)
	}
	if code, out = s.do(t, "POST", "/v1/invoices/"+i.ID+"/void", `{"reason":"SYNTH duplicate"}`, false); code != http.StatusForbidden {
		t.Fatalf("desk void = %d", code)
	}
	if string(out["error"]) != `"forbidden"` || len(out) != 1 {
		t.Fatalf("error body = %v", out)
	}
	if code, out = s.do(t, "POST", "/v1/invoices/"+i.ID+"/void", `{"reason":"SYNTH duplicate"}`, true); code != http.StatusOK {
		t.Fatalf("admin void = %d", code)
	}
	if v := field[InvoiceJSON](t, out["invoice"]); v.Status != "void" || v.VoidReason != "SYNTH duplicate" || v.VoidedAt == "" {
		t.Fatalf("void = %+v", v)
	}
}

func TestExpiredShowsOnRead(t *testing.T) {
	s := newServer(t)
	_, out := s.do(t, "POST", "/v1/quotes", strings.Replace(body, `"title"`, `"expires_on":"2026-11-30","title"`, 1), false)
	q := field[QuoteJSON](t, out["quote"])
	s.do(t, "POST", "/v1/quotes/"+q.ID+"/send", "", false)
	s.now = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	_, out = s.do(t, "GET", "/v1/quotes/"+q.ID, "", false)
	if got := field[QuoteJSON](t, out["quote"]); got.Status != "expired" {
		t.Fatalf("status = %s", got.Status)
	}
	if code, _ := s.do(t, "POST", "/v1/quotes/"+q.ID+"/accept", "", false); code != http.StatusBadRequest {
		t.Fatalf("accept expired = %d", code)
	}
}

func TestInvoiceDraftAndListOverHTTP(t *testing.T) {
	s := newServer(t)
	var ids []string
	for n := 0; n < 3; n++ {
		code, out := s.do(t, "POST", "/v1/invoices", strings.Replace(body, `"title"`, `"due_on":"2026-12-31","title"`, 1), false)
		if code != http.StatusCreated {
			t.Fatalf("create = %d", code)
		}
		ids = append(ids, field[InvoiceJSON](t, out["invoice"]).ID)
	}
	code, out := s.do(t, "PUT", "/v1/invoices/"+ids[0], `{"customer_ref":"`+synthCustomer+`","lines":[]}`, false)
	if code != http.StatusOK || field[InvoiceJSON](t, out["invoice"]).TotalCents != 0 {
		t.Fatalf("update = %d", code)
	}
	code, out = s.do(t, "GET", "/v1/invoices?customer_ref="+synthCustomer+"&limit=2", "", false)
	list := field[[]InvoiceJSON](t, out["invoices"])
	next := field[string](t, out["next"])
	// ids[0] lost its due date to the update above; the others keep it. The
	// three share a created_at, so which comes first is decided by id.
	if code != http.StatusOK || len(list) != 2 || next != list[1].ID || (list[0].ID != ids[0] && list[0].DueOn != "2026-12-31") {
		t.Fatalf("list = %d %d %q", code, len(list), next)
	}
	_, out = s.do(t, "GET", "/v1/invoices?limit=2&cursor="+next, "", false)
	if rest := field[[]InvoiceJSON](t, out["invoices"]); len(rest) != 1 || field[string](t, out["next"]) != "" {
		t.Fatalf("page 2 = %d", len(rest))
	}
	if code, _ = s.do(t, "GET", "/v1/quotes", "", false); code != http.StatusOK {
		t.Fatalf("empty quote list = %d", code)
	}
}

func TestRefusals(t *testing.T) {
	s := newServer(t)
	for name, c := range map[string]struct {
		method, path, body string
		want               int
	}{
		"unknown field":   {"POST", "/v1/quotes", `{"customer_ref":"` + synthCustomer + `","price":1}`, 400},
		"bad date":        {"POST", "/v1/invoices", `{"customer_ref":"` + synthCustomer + `","due_on":"23/11/2026"}`, 400},
		"no customer":     {"POST", "/v1/invoices", `{"title":"SYNTH"}`, 400},
		"trailing data":   {"POST", "/v1/quotes", `{"customer_ref":"` + synthCustomer + `"}{}`, 400},
		"bad id":          {"GET", "/v1/invoices/not-a-uuid", "", 404},
		"missing":         {"GET", "/v1/quotes/5c5c5c5c-0000-4000-8000-00000000ffff", "", 404},
		"bad limit":       {"GET", "/v1/invoices?limit=0", "", 400},
		"big limit":       {"GET", "/v1/invoices?limit=1000", "", 400},
		"bad cursor":      {"GET", "/v1/invoices?cursor=SYNTH", "", 400},
		"void no body":    {"POST", "/v1/invoices/5c5c5c5c-0000-4000-8000-00000000ffff/void", "", 400},
		"issue missing":   {"POST", "/v1/invoices/5c5c5c5c-0000-4000-8000-00000000ffff/issue", "", 404},
		"too many lines":  {"POST", "/v1/quotes", `{"customer_ref":"` + synthCustomer + `","lines":[` + strings.Repeat(`{"description":"x","quantity_milli":1,"unit_price_cents":1},`, 100) + `{"description":"x","quantity_milli":1,"unit_price_cents":1}]}`, 400},
		"negative amount": {"POST", "/v1/quotes", `{"customer_ref":"` + synthCustomer + `","lines":[{"description":"x","quantity_milli":1000,"unit_price_cents":-1}]}`, 400},
	} {
		code, out := s.do(t, c.method, c.path, c.body, true)
		if code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
		if len(out) != 1 || out["error"] == nil {
			t.Errorf("%s: body %v is not a code only", name, out)
		}
	}
	// No content type: refused.
	r := httptest.NewRequest("POST", "/v1/quotes", strings.NewReader(body))
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no content type = %d", w.Code)
	}
}
