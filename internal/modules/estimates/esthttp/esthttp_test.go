package esthttp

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
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/due"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/modules/estimates/gfesvc"
	"newmill-platform/internal/modules/estimates/sbsvc"
	"newmill-platform/internal/settings"
)

// Synthetic ids and values only.
const (
	tenantA   = "5d000000-0000-4000-8000-00000000000a"
	adminID   = "5d000000-0000-4000-8000-000000000001"
	clinOnID  = "5d000000-0000-4000-8000-000000000002"
	clinOffID = "5d000000-0000-4000-8000-000000000003"
	deskID    = "5d000000-0000-4000-8000-000000000004"
	clientRef = "5d000000-0000-4000-8000-0000000000c1"
	apptID    = "5d000000-0000-4000-8000-0000000000a1"
	typeID    = "5d000000-0000-4000-8000-0000000000e1"
	synthTIN  = "001234567"
)

func npi(first9 string) string { return first9 + string(estapi.NPICheckDigit(first9)) }

type team map[string]bool

func (t team) OnCareTeam(tenantID, clinician, client string) bool {
	return t[tenantID+"|"+clinician+"|"+client]
}

type clients struct{}

func (clients) NameAndDOB(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, error) {
	if ref != clientRef {
		return "", estapi.Date{}, estapi.ErrNotFound
	}
	return "SYNTH Avery Quill", estapi.Date{Year: 1990, Month: time.April, Day: 2}, nil
}

func (clients) NameDOBAddress(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, string, error) {
	n, dob, err := clients{}.NameAndDOB(ctx, a, ref)
	return n, dob, "1 SYNTH Lane, Synthtown HI 96813", err
}

type directory map[string]string

func (d directory) DisplayName(ctx context.Context, tenantID, userID string) (string, bool, error) {
	n, ok := d[userID]
	return n, ok, nil
}

type pubs struct{}

func (pubs) Publish(ctx context.Context, e estapi.DocEvent) error { return nil }

type bookings []due.Booking

func (b bookings) Bookings(ctx context.Context, a authz.Actor, from, to time.Time) ([]due.Booking, error) {
	return b, nil
}

// coverage is the Claims module's answer, by client; refused clients get
// an error.
type coverage struct {
	filed   map[string]bool
	refused bool
}

func (c *coverage) ClaimsWillBeFiled(ctx context.Context, tenantID string, a authz.Actor, client string) (bool, error) {
	if c.refused {
		return false, estapi.ErrNotFound
	}
	return c.filed[client], nil
}

var now = time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)

type rig struct {
	mux *http.ServeMux
	set *settings.Settings
	cov *coverage
}

func newRig(t *testing.T) *rig {
	t.Helper()
	chain := audit.NewMemoryStore()
	outbox := audit.NewMemoryOutbox(chain)
	w := audit.NewWriter(chain)
	ct := team{tenantA + "|" + clinOnID + "|" + clientRef: true}
	reg := settings.NewRegistry()
	if err := reg.Register(estimates.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	feeStore := feesvc.NewMemoryStore(outbox)
	fees, err := feesvc.NewService(feeStore, w, ct, "test")
	if err != nil {
		t.Fatal(err)
	}
	dir := directory{clinOnID: "SYNTH Dana Reyes"}
	gfes, err := gfesvc.NewService(gfesvc.Config{Store: gfesvc.NewMemoryStore(outbox), Fees: feeStore, Clients: clients{},
		Directory: dir, CareTeam: ct, Settings: set, Writer: w, Publisher: pubs{}, Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	sbs, err := sbsvc.NewService(sbsvc.Config{Store: sbsvc.NewMemoryStore(outbox), Fees: feeStore, Clients: clients{},
		Directory: dir, CareTeam: ct, Settings: set, Writer: w, Publisher: pubs{}, Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	b := bookings{{AppointmentID: apptID, ClientRef: clientRef, TypeID: typeID,
		BookedOn:  estapi.Date{Year: 2026, Month: time.November, Day: 20},
		ServiceOn: estapi.Date{Year: 2026, Month: time.December, Day: 1}}}
	cov := &coverage{filed: map[string]bool{}}
	d := &Deps{Fees: fees, GFEs: gfes, Superbills: sbs, Settings: set, Bookings: b, Coverage: cov, Clock: func() time.Time { return now }}
	mux := http.NewServeMux()
	d.Mount(mux, testWith)
	return &rig{mux: mux, set: set, cov: cov}
}

// testWith stands in for the core's session check: the role and user come
// from test headers.
func testWith(h ActorHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r, authz.Actor{TenantID: tenantA, UserID: r.Header.Get("X-Test-User"),
			Role: authz.Role(r.Header.Get("X-Test-Role")), MFAVerified: true})
	}
}

func (r *rig) do(t *testing.T, role authz.Role, user, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if s, ok := body.(string); ok {
		rd = bytes.NewReader([]byte(s))
	} else if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("X-Test-User", user)
	req.Header.Set("X-Test-Role", string(role))
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func want(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
}

func (r *rig) setUpBilling(t *testing.T) {
	t.Helper()
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/billing-identity", identityJSON{
		LegalName: "SYNTH Counseling LLC", NPI: npi("100000000"), TIN: synthTIN, AddressLine1: "1 SYNTH Way",
		City: "Synthtown", State: "HI", Postal: "96813", Phone: "555-0100", DefaultPOS: "11"}), http.StatusNoContent)
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/clinicians/"+clinOnID+"/billing", clinicianJSON{
		NPI: npi("100000001"), LicenceType: "LMFT", LicenceState: "HI"}), http.StatusNoContent)
}

func gfeBody() gfeIssueJSON {
	return gfeIssueJSON{PrimaryService: "SYNTH weekly individual therapy", Delivery: "paper",
		ScheduledOn: "2026-12-01",
		Lines: []lineJSON{{RenderingClinicianID: clinOnID, DateOfService: "2026-12-01", Code: "90837",
			Label: "SYNTH Individual therapy, 53+ minutes", Units: 1, ChargeCents: 17_000, PlaceOfService: "11"}}}
}

func TestIdentityMasksTIN(t *testing.T) {
	r := newRig(t)
	r.setUpBilling(t)
	rec := r.do(t, authz.RoleAdmin, adminID, "GET", "/v1/estimates/billing-identity", nil)
	want(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), synthTIN) || !strings.Contains(rec.Body.String(), "*****4567") {
		t.Fatalf("TIN not masked: %s", rec.Body.String())
	}
	// Sending the masked TIN back keeps the one on file.
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/billing-identity", identityJSON{
		LegalName: "SYNTH Counseling Group LLC", NPI: npi("100000000"), TIN: "*****4567", AddressLine1: "1 SYNTH Way",
		City: "Synthtown", State: "HI", Postal: "96813", Phone: "555-0100", DefaultPOS: "11"}), http.StatusNoContent)
	rec = r.do(t, authz.RoleAdmin, adminID, "GET", "/v1/estimates/billing-identity", nil)
	if !strings.Contains(rec.Body.String(), "*****4567") || !strings.Contains(rec.Body.String(), "Group") {
		t.Fatalf("identity not kept: %s", rec.Body.String())
	}
	// Front desk may not change it.
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "POST", "/v1/estimates/billing-identity", identityJSON{}), http.StatusForbidden)
}

func TestFees(t *testing.T) {
	r := newRig(t)
	f := feeJSON{AppointmentTypeID: typeID, Code: "90837", Label: "SYNTH Individual therapy", PriceCents: 17_000,
		DefaultUnits: 1, Active: true}
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "POST", "/v1/estimates/fees", f), http.StatusForbidden)
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/fees", f), http.StatusOK)
	rec := r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/fees", f)
	want(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), `"duplicate_active"`) {
		t.Fatalf("reason missing: %s", rec.Body.String())
	}
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/fees", nil)
	want(t, rec, http.StatusOK)
	var list []feeJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Code != "90837" {
		t.Fatalf("list %v %v", list, err)
	}
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/estimates/fees", `{"code":"90837","extra":1}`), http.StatusBadRequest)
}

func TestIssueGFEAndPage(t *testing.T) {
	r := newRig(t)
	r.setUpBilling(t)
	// Off the care team.
	want(t, r.do(t, authz.RoleClinician, clinOffID, "POST", "/v1/customers/"+clientRef+"/estimates", gfeBody()), http.StatusForbidden)
	rec := r.do(t, authz.RoleClinician, clinOnID, "POST", "/v1/customers/"+clientRef+"/estimates", gfeBody())
	want(t, rec, http.StatusCreated)
	var g gfeJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil || g.ID == "" || g.Status != "issued" || g.TotalCents != 17_000 {
		t.Fatalf("issued %+v %v", g, err)
	}
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/"+g.ID, nil), http.StatusOK)
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/"+g.ID+"/page", nil)
	want(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.HasPrefix(csp, "default-src 'none'") {
		t.Fatalf("csp %q", csp)
	}
	rec = r.do(t, authz.RoleAdmin, adminID, "GET", "/v1/customers/"+clientRef+"/estimates", nil)
	want(t, rec, http.StatusOK)
	var list []gfeJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	want(t, r.do(t, authz.RoleAdmin, adminID, "GET", "/v1/estimates/not-an-id", nil), http.StatusNotFound)
	want(t, r.do(t, authz.RoleAdmin, adminID, "GET", "/v1/estimates/"+apptID, nil), http.StatusNotFound)
}

func TestIssueGFEReasons(t *testing.T) {
	r := newRig(t)
	rec := r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/customers/"+clientRef+"/estimates", gfeBody())
	want(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "clinician_billing_missing") {
		t.Fatalf("reason: %s", rec.Body.String())
	}
	r.setUpBilling(t)
	b := gfeBody()
	b.Delivery = "pigeon"
	rec = r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/customers/"+clientRef+"/estimates", b)
	want(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), `"delivery"`) {
		t.Fatalf("reason: %s", rec.Body.String())
	}
	b = gfeBody()
	b.Lines[0].DateOfService = "12/01/2026"
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/customers/"+clientRef+"/estimates", b), http.StatusBadRequest)
}

func TestSuperbill(t *testing.T) {
	r := newRig(t)
	r.setUpBilling(t)
	body := sbIssueJSON{PeriodFrom: "2026-11-01", PeriodTo: "2026-11-30", Diagnoses: []string{"F41.1"},
		Lines: []lineJSON{{RenderingClinicianID: clinOnID, AppointmentRef: apptID, DateOfService: "2026-11-03",
			Code: "90837", Label: "SYNTH Individual therapy", Units: 1, ChargeCents: 17_000, PlaceOfService: "11",
			DiagPointers: []int{1}, PaidCents: 17_000}}}
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "POST", "/v1/customers/"+clientRef+"/superbills", body), http.StatusForbidden)
	rec := r.do(t, authz.RoleClinician, clinOnID, "POST", "/v1/customers/"+clientRef+"/superbills", body)
	want(t, rec, http.StatusCreated)
	var sb sbJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &sb); err != nil || sb.ID == "" || sb.TotalPaidCents != 17_000 {
		t.Fatalf("issued %+v %v", sb, err)
	}
	want(t, r.do(t, authz.RoleClinician, clinOnID, "GET", "/v1/superbills/"+sb.ID+"/page", nil), http.StatusOK)
	// Off the care team, a superbill reads as not there.
	want(t, r.do(t, authz.RoleClinician, clinOffID, "GET", "/v1/superbills/"+sb.ID, nil), http.StatusNotFound)
}

func TestSelfPayAndDue(t *testing.T) {
	r := newRig(t)
	r.setUpBilling(t)
	rec := r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/customers/"+clientRef+"/self-pay", nil)
	want(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"self_pay":true`) || !strings.Contains(rec.Body.String(), `"set":false`) {
		t.Fatalf("unset self-pay: %s", rec.Body.String())
	}
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/due", nil)
	want(t, rec, http.StatusOK)
	var items []dueJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil || len(items) != 1 {
		t.Fatalf("due %s %v", rec.Body.String(), err)
	}
	// An estimate covering the date clears it.
	want(t, r.do(t, authz.RoleAdmin, adminID, "POST", "/v1/customers/"+clientRef+"/estimates", gfeBody()), http.StatusCreated)
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/due", nil)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("still due: %s", rec.Body.String())
	}
	// Insured clients need none.
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "POST", "/v1/customers/"+clientRef+"/self-pay", selfPayJSON{SelfPay: false}), http.StatusNoContent)
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/customers/"+clientRef+"/self-pay", nil)
	if !strings.Contains(rec.Body.String(), `"self_pay":false`) {
		t.Fatalf("self-pay: %s", rec.Body.String())
	}
	// The flag off empties the list.
	if err := r.set.Set(context.Background(), tenantA, estimates.SettingFlagDueOnBooking, "false", adminID, now); err != nil {
		t.Fatal(err)
	}
	rec = r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/due", nil)
	want(t, rec, http.StatusOK)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("flag off: %s", rec.Body.String())
	}
}

func TestMountNeedsServices(t *testing.T) {
	mux := http.NewServeMux()
	(&Deps{}).Mount(mux, testWith)
	var d *Deps
	d.Mount(mux, testWith)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/estimates/fees", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("mounted without services: %d", rec.Code)
	}
}

func TestClaimsCoverage(t *testing.T) {
	r := newRig(t)
	r.setUpBilling(t)
	selfPay := func() string {
		return r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/customers/"+clientRef+"/self-pay", nil).Body.String()
	}
	dueCount := func() int {
		var items []dueJSON
		_ = json.Unmarshal(r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/estimates/due", nil).Body.Bytes(), &items)
		return len(items)
	}
	// Claims will be filed and staff have not said: not self-pay, no estimate due.
	r.cov.filed[clientRef] = true
	if b := selfPay(); !strings.Contains(b, `"self_pay":false`) || !strings.Contains(b, `"claims_filed":true`) {
		t.Fatalf("filed: %s", b)
	}
	if n := dueCount(); n != 0 {
		t.Fatalf("due with claims filed: %d", n)
	}
	// What staff save wins over the Claims module's answer.
	want(t, r.do(t, authz.RoleFrontDesk, deskID, "POST", "/v1/customers/"+clientRef+"/self-pay", selfPayJSON{SelfPay: true}), http.StatusNoContent)
	if b := selfPay(); !strings.Contains(b, `"self_pay":true`) || strings.Contains(b, "claims_filed") {
		t.Fatalf("saved: %s", b)
	}
	if n := dueCount(); n != 1 {
		t.Fatalf("due after saving self-pay: %d", n)
	}
}

func TestClaimsCoverageRefusedCountsAsSelfPay(t *testing.T) {
	r := newRig(t)
	r.cov.refused = true
	b := r.do(t, authz.RoleFrontDesk, deskID, "GET", "/v1/customers/"+clientRef+"/self-pay", nil).Body.String()
	if !strings.Contains(b, `"self_pay":true`) {
		t.Fatalf("refused: %s", b)
	}
}
