//go:build !assembly || m_estimates

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

// estFake adds the Estimates calls to the window's fake server. Synthetic
// values only.
type estFake struct {
	*fakeAPI
	fees        []coreclient.Fee
	issued      []coreclient.NewEstimate
	bills       []coreclient.NewSuperbill
	selfPay     *bool
	identity    *coreclient.BillingIdentity
	issueErr    error
	page        []byte
	claimsFiled bool
	estCalls    []string
}

const fakeFee = "6c6c6c6c-0000-4000-8000-0000000000f1"

func (f *estFake) Fees(ctx context.Context) ([]coreclient.Fee, error) { return f.fees, nil }
func (f *estFake) PutFee(ctx context.Context, fee coreclient.Fee) (coreclient.Fee, error) {
	f.estCalls = append(f.estCalls, "fee "+fee.Code)
	fee.ID = fakeFee
	f.fees = append(f.fees, fee)
	return fee, nil
}
func (f *estFake) BillingIdentity(ctx context.Context) (coreclient.BillingIdentity, bool, error) {
	if f.identity == nil {
		return coreclient.BillingIdentity{}, false, nil
	}
	return *f.identity, true, nil
}
func (f *estFake) PutBillingIdentity(ctx context.Context, b coreclient.BillingIdentity) error {
	f.identity = &b
	return nil
}
func (f *estFake) ClinicianBilling(ctx context.Context, userID string) (coreclient.ClinicianBilling, bool, error) {
	return coreclient.ClinicianBilling{UserID: userID}, false, nil
}
func (f *estFake) PutClinicianBilling(ctx context.Context, b coreclient.ClinicianBilling) error {
	f.estCalls = append(f.estCalls, "clinician "+b.UserID)
	return nil
}
func (f *estFake) SelfPay(ctx context.Context, clientID string) (bool, bool, error) {
	if f.selfPay == nil {
		// As the server answers: unset is self-pay unless claims will be filed.
		return !f.claimsFiled, false, nil
	}
	return *f.selfPay, true, nil
}
func (f *estFake) SetSelfPay(ctx context.Context, clientID string, v bool) error {
	f.selfPay = &v
	return nil
}
func (f *estFake) Estimates(ctx context.Context, clientID string) ([]coreclient.Estimate, error) {
	at := time.Date(2026, 11, 20, 20, 0, 0, 0, time.UTC)
	return []coreclient.Estimate{{ID: "6c6c6c6c-0000-4000-8000-0000000000b1", PrimaryService: "SYNTH weekly therapy",
		TotalCents: 17000, Status: "issued", IssuedAt: &at}}, nil
}
func (f *estFake) IssueEstimate(ctx context.Context, clientID string, in coreclient.NewEstimate) (coreclient.Estimate, error) {
	if f.issueErr != nil {
		return coreclient.Estimate{}, f.issueErr
	}
	f.issued = append(f.issued, in)
	return coreclient.Estimate{ID: "x"}, nil
}
func (f *estFake) Superbills(ctx context.Context, clientID string) ([]coreclient.Superbill, error) {
	return nil, nil
}
func (f *estFake) IssueSuperbill(ctx context.Context, clientID string, in coreclient.NewSuperbill) (coreclient.Superbill, error) {
	f.bills = append(f.bills, in)
	return coreclient.Superbill{ID: "y"}, nil
}
func (f *estFake) EstimatesDue(ctx context.Context) ([]coreclient.EstimateDue, error) {
	return []coreclient.EstimateDue{{AppointmentID: "a", ClientID: fakeClient, TypeID: fakeType, BookedOn: "2026-11-20",
		ServiceOn: "2026-12-01", DueBy: "2026-11-23", Overdue: true}}, nil
}
func (f *estFake) EstimatePage(ctx context.Context, id string) ([]byte, error) { return f.page, nil }
func (f *estFake) SuperbillPage(ctx context.Context, id string) ([]byte, error) {
	return nil, &coreclient.APIError{Status: http.StatusNotFound}
}

func estSignedIn(t *testing.T, role string) (*liveHandler, *estFake) {
	t.Helper()
	f := &estFake{fakeAPI: &fakeAPI{role: role}, page: []byte("<p>SYNTH page</p>")}
	f.fees = []coreclient.Fee{{ID: fakeFee, Code: "90837", Label: "SYNTH Individual therapy", PriceCents: 17000, DefaultUnits: 1, Active: true}}
	h := newLiveHandler(f, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, f
}

func TestEstimatesDueList(t *testing.T) {
	h, _ := estSignedIn(t, "front_desk")
	rec := send(h, http.MethodGet, "/estimates", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "SYNTH &lt;Alder&gt;") || !strings.Contains(body, "overdue") ||
		!strings.Contains(body, `href="/estimates"`) {
		t.Fatalf("due list = %d %s", rec.Code, body)
	}
}

func TestEstimatesNotInstalled(t *testing.T) {
	h, _ := signedIn(t, "admin")
	if rec := send(h, http.MethodGet, "/estimates", nil); !strings.Contains(rec.Body.String(), "not installed") {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestIssueEstimateFromForm(t *testing.T) {
	h, f := estSignedIn(t, "clinician")
	rec := send(h, http.MethodGet, "/estimates/client/"+fakeClient+"?date=2026-12-01", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "New estimate") || !strings.Contains(body, "$170.00") ||
		!strings.Contains(body, "Diagnosis codes") || !strings.Contains(body, `value="2026-12-01"`) {
		t.Fatalf("client page = %d %s", rec.Code, body)
	}
	form := url.Values{"primary_service": {"SYNTH weekly therapy"}, "scheduled_on": {"2026-12-01"}, "delivery": {"paper"},
		"diagnoses": {"f41.1, F32.1"}, "every": {"week"}, "count": {"12"}, "from": {"2026-12-01"}, "to": {"2027-02-16"},
		"line0_fee": {fakeFee}, "line0_date": {"2026-12-01"}, "line0_units": {"2"}, "line0_clinician": {fakeClinician}}
	rec = send(h, http.MethodPost, "/estimates/client/"+fakeClient+"/estimate", form)
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/estimates/client/"+fakeClient) {
		t.Fatalf("issue went to %q: %s", loc, rec.Body.String())
	}
	if len(f.issued) != 1 {
		t.Fatal("nothing issued")
	}
	in := f.issued[0]
	l := in.Lines[0]
	if l.ChargeCents != 34000 || l.Code != "90837" || l.PlaceOfService != "11" || len(l.DiagPointers) != 2 ||
		in.Diagnoses[0] != "F41.1" || in.Recurring == nil || in.Recurring.Count != 12 {
		t.Fatalf("issued %+v", in)
	}
}

func TestIssueEstimateShowsReason(t *testing.T) {
	h, f := estSignedIn(t, "admin")
	f.issueErr = &coreclient.ReasonError{APIError: &coreclient.APIError{Status: 400, Code: "invalid"}, Reason: "billing_identity_missing"}
	form := url.Values{"primary_service": {"SYNTH"}, "delivery": {"paper"}, "line0_fee": {fakeFee}, "line0_date": {"2026-12-01"},
		"line0_units": {"1"}, "line0_clinician": {fakeClinician}}
	rec := send(h, http.MethodPost, "/estimates/client/"+fakeClient+"/estimate", form)
	if !strings.Contains(rec.Body.String(), "billing details first") {
		t.Fatalf("got %s", rec.Body.String())
	}
	rec = send(h, http.MethodPost, "/estimates/client/"+fakeClient+"/estimate", url.Values{"primary_service": {"SYNTH"}})
	if !strings.Contains(rec.Body.String(), "at least one service line") {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestFrontDeskForms(t *testing.T) {
	h, f := estSignedIn(t, "front_desk")
	body := send(h, http.MethodGet, "/estimates/client/"+fakeClient, nil).Body.String()
	if strings.Contains(body, "Diagnosis codes") || strings.Contains(body, "New superbill") {
		t.Fatal("front desk is offered diagnoses or superbills")
	}
	send(h, http.MethodPost, "/estimates/client/"+fakeClient+"/selfpay", url.Values{"self_pay": {"no"}})
	if f.selfPay == nil || *f.selfPay {
		t.Fatal("self-pay not saved")
	}
}

func TestIssueSuperbillFromForm(t *testing.T) {
	h, f := estSignedIn(t, "clinician")
	form := url.Values{"period_from": {"2026-11-01"}, "period_to": {"2026-11-30"}, "diagnoses": {"F41.1"},
		"line0_fee": {fakeFee}, "line0_date": {"2026-11-03"}, "line0_units": {"1"}, "line0_clinician": {fakeClinician},
		"line0_paid": {"$170"}}
	send(h, http.MethodPost, "/estimates/client/"+fakeClient+"/superbill", form)
	if len(f.bills) != 1 || f.bills[0].Lines[0].PaidCents != 17000 {
		t.Fatalf("bills %+v", f.bills)
	}
}

func TestIssuedPageFramed(t *testing.T) {
	h, _ := estSignedIn(t, "admin")
	rec := send(h, http.MethodGet, "/estimates/view/estimate/6c6c6c6c-0000-4000-8000-0000000000b1?client="+fakeClient, nil)
	if !strings.Contains(rec.Body.String(), `sandbox=""`) || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-src 'self'") {
		t.Fatalf("frame page: %s %s", rec.Header().Get("Content-Security-Policy"), rec.Body.String())
	}
	rec = send(h, http.MethodGet, "/estimates/doc/estimate/6c6c6c6c-0000-4000-8000-0000000000b1", nil)
	if rec.Body.String() != "<p>SYNTH page</p>" || !strings.HasPrefix(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("doc: %q %q", rec.Header().Get("Content-Security-Policy"), rec.Body.String())
	}
	if rec := send(h, http.MethodGet, "/estimates/doc/superbill/x", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing superbill = %d", rec.Code)
	}
	if rec := send(h, http.MethodGet, "/estimates/doc/other/x", nil); rec.Code != http.StatusNotFound {
		t.Fatal("unknown kind served")
	}
}

func TestBillingSetup(t *testing.T) {
	h, f := estSignedIn(t, "admin")
	body := send(h, http.MethodGet, "/estimates/billing", nil).Body.String()
	if !strings.Contains(body, "Clinic billing details") || !strings.Contains(body, "SYNTH Clinician") {
		t.Fatalf("billing page %s", body)
	}
	send(h, http.MethodPost, "/estimates/billing/fee", url.Values{"code": {"90834"}, "label": {"SYNTH 45 min"}, "price": {"140"}, "units": {"1"}})
	send(h, http.MethodPost, "/estimates/billing/identity", url.Values{"legal_name": {"SYNTH Counseling"}, "state": {"hi"}})
	if f.identity == nil || f.identity.State != "HI" || len(f.estCalls) == 0 || f.estCalls[0] != "fee 90834" {
		t.Fatalf("calls %v %+v", f.estCalls, f.identity)
	}
	rec := send(h, http.MethodPost, "/estimates/billing/fee", url.Values{"code": {"90834"}, "price": {"abc"}})
	if !strings.Contains(rec.Body.String(), "Check the price") {
		t.Fatal("bad price accepted")
	}
	// A clinician sees only their own billing row and no clinic details.
	h2, _ := estSignedIn(t, "clinician")
	body = send(h2, http.MethodGet, "/estimates/billing", nil).Body.String()
	if strings.Contains(body, "Clinic billing details") || !strings.Contains(body, "SYNTH Clinician") {
		t.Fatalf("clinician billing page %s", body)
	}
}

func TestMoneyAndCents(t *testing.T) {
	for in, want := range map[int64]string{0: "$0.00", 5: "$0.05", 17000: "$170.00", 123456: "$1234.56", -150: "-$1.50"} {
		if got := money(in); got != want {
			t.Errorf("money(%d) = %q", in, got)
		}
	}
	for in, want := range map[string]int64{"170": 17000, "170.5": 17050, "$1,170.00": 117000, ".25": 25} {
		if got, ok := parseCents(in); !ok || got != want {
			t.Errorf("parseCents(%q) = %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "abc", "1.234", "-5", "."} {
		if _, ok := parseCents(in); ok {
			t.Errorf("parseCents(%q) accepted", in)
		}
	}
	if estFriendly(errors.New("x")) != "Cannot reach the server." {
		t.Error("plain error")
	}
}

func TestSelfPayHints(t *testing.T) {
	h, f := estSignedIn(t, "front_desk")
	if body := send(h, http.MethodGet, "/estimates/client/"+fakeClient, nil).Body.String(); !strings.Contains(body, "counts as self-pay") {
		t.Fatal("unset self-pay hint missing")
	}
	f.claimsFiled = true
	if body := send(h, http.MethodGet, "/estimates/client/"+fakeClient, nil).Body.String(); !strings.Contains(body, "Claims will be filed") {
		t.Fatal("claims hint missing")
	}
}
