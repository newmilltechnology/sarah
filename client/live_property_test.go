//go:build !assembly || m_property

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeProperty = "6c6c6c6c-0000-4000-8000-0000000000a7"
	fakeUnit     = "6c6c6c6c-0000-4000-8000-0000000000a8"
	fakeVendor   = "6c6c6c6c-0000-4000-8000-0000000000a9"
	fakePending  = "6c6c6c6c-0000-4000-8000-0000000000aa"
	fakeVendU    = "6c6c6c6c-0000-4000-8000-0000000000ac"
	fakeVendU2   = "6c6c6c6c-0000-4000-8000-0000000000ad"
	fakeTech     = "6c6c6c6c-0000-4000-8000-0000000000ae"
	fakeActive   = "6c6c6c6c-0000-4000-8000-0000000000ab"
)

// propertyFake is the window's fake server with the property routes.
type propertyFake struct {
	*fakeAPI
	failWith       error
	depositSettled bool
}

func (p *propertyFake) Properties(ctx context.Context) ([]coreclient.Property, error) {
	if p.failWith != nil {
		return nil, p.failWith
	}
	return []coreclient.Property{{ID: fakeProperty, Name: "SYNTH <Court>", Street: "1 Example Way", City: "Testville", Kind: "residential"}}, nil
}
func (p *propertyFake) CreateProperty(ctx context.Context, in coreclient.Property) (coreclient.Property, error) {
	p.log("property:" + in.Name + ":" + in.Kind)
	return coreclient.Property{ID: fakeProperty}, nil
}
func (p *propertyFake) PropertyDetail(ctx context.Context, id string) (coreclient.PropertyDetail, error) {
	return coreclient.PropertyDetail{Property: coreclient.Property{ID: id, Name: "SYNTH <Court>", Street: "1 Example Way", City: "Testville", Kind: "residential"},
		Units: []coreclient.PropertyUnit{{ID: fakeUnit, PropertyID: id, Label: "2B", Bedrooms: 2, Bathrooms: 1, MarketRentCents: 150050, Status: "vacant"}}}, nil
}
func (p *propertyFake) CreateUnit(ctx context.Context, propertyID string, u coreclient.PropertyUnit) (coreclient.PropertyUnit, error) {
	p.log("unit:" + u.Label + ":" + dollars(u.MarketRentCents))
	return u, nil
}
func (p *propertyFake) MaintenanceRequests(ctx context.Context, openOnly bool) ([]coreclient.MaintenanceRequest, error) {
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	return []coreclient.MaintenanceRequest{
		{ID: fakePending, UnitID: fakeUnit, Category: "heating_cooling", Priority: "normal", Summary: "SYNTH no <heat>", Status: "pending", CreatedAt: at},
		{ID: fakeActive, UnitID: fakeUnit, Category: "plumbing", Priority: "urgent", Summary: "SYNTH flood", Status: "open", Emergency: true, CreatedAt: at},
	}, nil
}
func (p *propertyFake) OpenMaintenanceRequest(ctx context.Context, in coreclient.NewMaintenanceRequest) (coreclient.MaintenanceRequest, error) {
	p.log("open:" + in.UnitID + ":" + in.Summary + ":" + map[bool]string{true: "emergency", false: "normal"}[in.Emergency])
	return coreclient.MaintenanceRequest{}, nil
}
func (p *propertyFake) ApproveMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (coreclient.MaintenanceRequest, error) {
	p.log("approve:" + id + ":" + userID + ":" + vendorID)
	if p.role != "admin" {
		return coreclient.MaintenanceRequest{}, &coreclient.APIError{Status: 403, Code: "forbidden"}
	}
	return coreclient.MaintenanceRequest{}, nil
}
func (p *propertyFake) AssignMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (coreclient.MaintenanceRequest, error) {
	p.log("assign:" + id + ":" + userID + ":" + vendorID)
	return coreclient.MaintenanceRequest{}, nil
}
func (p *propertyFake) DeclineMaintenanceRequest(ctx context.Context, id, reason string) (coreclient.MaintenanceRequest, error) {
	p.log("decline:" + id + ":" + reason)
	return coreclient.MaintenanceRequest{}, nil
}
func (p *propertyFake) MoveMaintenanceRequest(ctx context.Context, id, to, on string) (coreclient.MaintenanceRequest, error) {
	p.log("move:" + id + ":" + to + ":" + on)
	return coreclient.MaintenanceRequest{}, nil
}
func (p *propertyFake) Vendors(ctx context.Context) ([]coreclient.Vendor, error) {
	return []coreclient.Vendor{{ID: fakeVendor, Name: "SYNTH Pipes Co", Trade: "plumbing"}, {ID: "old", Name: "SYNTH Old Co", Trade: "other", Archived: true}}, nil
}
func (p *propertyFake) CreateVendor(ctx context.Context, v coreclient.Vendor) (coreclient.Vendor, error) {
	p.log("vendor:" + v.Name + ":" + v.Trade)
	return v, nil
}
func (p *propertyFake) UpdateVendor(ctx context.Context, v coreclient.Vendor) (coreclient.Vendor, error) {
	p.log("vendorupdate:" + v.ID + ":" + map[bool]string{true: "archived", false: "kept"}[v.Archived])
	return v, nil
}

func (p *propertyFake) Staff(ctx context.Context) ([]coreclient.Staff, error) {
	staff, _ := p.fakeAPI.Staff(ctx)
	return append(staff, coreclient.Staff{ID: fakeVendU, DisplayName: "SYNTH <Vee>", Role: "vendor"},
		coreclient.Staff{ID: fakeVendU2, DisplayName: "SYNTH Wes", Role: "vendor"},
		coreclient.Staff{ID: fakeTech, DisplayName: "SYNTH Tess", Role: "maintenance_tech"}), nil
}
func (p *propertyFake) VendorMembers(ctx context.Context, vendorID string) ([]string, error) {
	if vendorID == fakeVendor {
		return []string{fakeVendU}, nil
	}
	return nil, nil
}
func (p *propertyFake) AddVendorMember(ctx context.Context, vendorID, userID string) error {
	p.log("link:" + vendorID + ":" + userID)
	return nil
}
func (p *propertyFake) RemoveVendorMember(ctx context.Context, userID string) error {
	p.log("unlink:" + userID)
	return nil
}

func signedInProperty(t *testing.T, role string) (*liveHandler, *propertyFake) {
	t.Helper()
	p := &propertyFake{fakeAPI: &fakeAPI{role: role}}
	h := newLiveHandler(p, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, p
}

func last(calls []string) string {
	if len(calls) == 0 {
		return ""
	}
	return calls[len(calls)-1]
}

func TestPropertyPagesAdmin(t *testing.T) {
	h, p := signedInProperty(t, "admin")
	body := send(h, http.MethodGet, "/property", nil).Body.String()
	for _, want := range []string{`href="/property">Property</a>`, "SYNTH &lt;Court&gt;", "Add a property", "1 request waiting for approval", "1 emergency request with no one assigned"} {
		if !strings.Contains(body, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	if strings.Contains(body, "SYNTH <Court>") {
		t.Fatal("name not escaped")
	}
	rec := send(h, http.MethodPost, "/property/properties", url.Values{"name": {"SYNTH Court"}, "street": {"1 Example Way"}, "city": {"Testville"}, "kind": {"residential"}})
	if rec.Header().Get("Location") != "/property/p/"+fakeProperty || last(p.calls) != "property:SYNTH Court:residential" {
		t.Fatalf("create property went to %q, %v", rec.Header().Get("Location"), p.calls)
	}
	body = send(h, http.MethodGet, "/property/p/"+fakeProperty, nil).Body.String()
	if !strings.Contains(body, "$1,500.50") || !strings.Contains(body, "Add a unit") {
		t.Error("detail page")
	}
	send(h, http.MethodPost, "/property/p/"+fakeProperty+"/units", url.Values{"label": {"3C"}, "market_rent": {"1,250.5"}, "status": {"vacant"}})
	if last(p.calls) != "unit:3C:$1,250.50" {
		t.Errorf("unit call %q", last(p.calls))
	}
	if rec := send(h, http.MethodPost, "/property/p/"+fakeProperty+"/units", url.Values{"label": {"3C"}, "bedrooms": {"two"}}); !strings.Contains(rec.Header().Get("Location"), "error=invalid") {
		t.Errorf("bad number went to %q", rec.Header().Get("Location"))
	}

	body = send(h, http.MethodGet, "/property/requests", nil).Body.String()
	for _, want := range []string{"Waiting for approval", "SYNTH no &lt;heat&gt;", "heating cooling", "Approve", "Decline", "SYNTH &lt;Court&gt;, 2B",
		"emergency</span>", "No one yet", `value="vendor:` + fakeVendor + `"`, `value="user:` + fakeAdmin + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("requests page lacks %q", want)
		}
	}
	if !strings.Contains(body, `value="user:`+fakeTech+`"`) || strings.Contains(body, `value="user:`+fakeVendU+`"`) {
		t.Error("tech not offered, or a vendor user offered as staff")
	}
	if strings.Contains(body, "SYNTH Old Co") || strings.Contains(body, `value="user:`+fakeClinician+`"`) {
		t.Error("archived vendor or a non-tech offered as assignee")
	}
	if strings.Index(body, "SYNTH flood") > strings.Index(body, "Open a request") {
		t.Error("emergency not listed")
	}
	rec = send(h, http.MethodPost, "/property/requests/"+fakePending+"/approve", url.Values{"assignee": {"vendor:" + fakeVendor}})
	if last(p.calls) != "approve:"+fakePending+"::"+fakeVendor || !strings.Contains(rec.Header().Get("Location"), "notice=approved") {
		t.Errorf("approve %q %q", last(p.calls), rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/property/requests/"+fakePending+"/approve", url.Values{"assignee": {"nobody"}}); !strings.Contains(rec.Header().Get("Location"), "error=invalid") {
		t.Error("bad assignee accepted")
	}
	send(h, http.MethodPost, "/property/requests/"+fakeActive+"/assign", url.Values{"assignee": {"user:" + fakeAdmin}})
	if last(p.calls) != "assign:"+fakeActive+":"+fakeAdmin+":" {
		t.Errorf("assign %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/requests/"+fakePending+"/decline", url.Values{"reason": {"SYNTH resident to handle"}})
	if last(p.calls) != "decline:"+fakePending+":SYNTH resident to handle" {
		t.Errorf("decline %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/requests/"+fakeActive+"/move", url.Values{"to": {"scheduled"}, "on": {"2026-11-25"}})
	if last(p.calls) != "move:"+fakeActive+":scheduled:2026-11-25" {
		t.Errorf("schedule %q", last(p.calls))
	}
	if rec := send(h, http.MethodPost, "/property/requests/"+fakeActive+"/move", url.Values{"to": {"scheduled"}, "on": {"soon"}}); !strings.Contains(rec.Header().Get("Location"), "error=invalid") {
		t.Error("bad date accepted")
	}
	send(h, http.MethodPost, "/property/requests", url.Values{"unit_id": {fakeUnit}, "category": {"plumbing"}, "priority": {"urgent"}, "summary": {"SYNTH flood"}, "emergency": {"on"}})
	if last(p.calls) != "open:"+fakeUnit+":SYNTH flood:emergency" {
		t.Errorf("open %q", last(p.calls))
	}

	body = send(h, http.MethodGet, "/property/vendors", nil).Body.String()
	if !strings.Contains(body, "SYNTH Pipes Co") || !strings.Contains(body, "Add a vendor") || !strings.Contains(body, "pill archived") {
		t.Error("vendors page")
	}
	if strings.Contains(body, "SYNTH <Vee>") || !strings.Contains(body, "SYNTH &lt;Vee&gt; <form") || !strings.Contains(body, `<option value="`+fakeVendU2+`">SYNTH Wes</option>`) ||
		strings.Contains(body, `<option value="`+fakeVendU+`"`) || strings.Contains(body, `<option value="`+fakeTech+`"`) {
		t.Error("vendor members: linked shown with Unlink, only unlinked vendor users offered")
	}
	if rec := send(h, http.MethodPost, "/property/vendors/"+fakeVendor+"/members", url.Values{"user_id": {fakeVendU2}}); last(p.calls) != "link:"+fakeVendor+":"+fakeVendU2 || !strings.Contains(rec.Header().Get("Location"), "notice=linked") {
		t.Errorf("link %q %q", last(p.calls), rec.Header().Get("Location"))
	}
	send(h, http.MethodPost, "/property/members/"+fakeVendU+"/remove", nil)
	if last(p.calls) != "unlink:"+fakeVendU {
		t.Errorf("unlink %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/vendors", url.Values{"name": {"SYNTH Sparks"}, "trade": {"electrical"}})
	if last(p.calls) != "vendor:SYNTH Sparks:electrical" {
		t.Errorf("vendor %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/vendors/"+fakeVendor+"/archive", nil)
	if last(p.calls) != "vendorupdate:"+fakeVendor+":archived" {
		t.Errorf("archive %q", last(p.calls))
	}
}

func TestPropertyPagesFrontDesk(t *testing.T) {
	h, p := signedInProperty(t, "front_desk")
	body := send(h, http.MethodGet, "/property/requests", nil).Body.String()
	if strings.Contains(body, "/approve\"") || strings.Contains(body, "Reassign") || !strings.Contains(body, "Open a request") {
		t.Error("front desk offered the administrator's decisions")
	}
	if body := send(h, http.MethodGet, "/property", nil).Body.String(); strings.Contains(body, "Add a property") {
		t.Error("front desk offered Add a property")
	}
	// The server refuses anyway; the page says why.
	rec := send(h, http.MethodPost, "/property/requests/"+fakePending+"/approve", url.Values{"assignee": {"vendor:" + fakeVendor}})
	if !strings.Contains(rec.Header().Get("Location"), "error=forbidden") {
		t.Errorf("refusal went to %q", rec.Header().Get("Location"))
	}
	if !strings.Contains(send(h, http.MethodGet, "/property/requests?error=forbidden", nil).Body.String(), "Only the administrator") {
		t.Error("no refusal message")
	}
	if !strings.Contains(send(h, http.MethodGet, "/property/requests?error=%3Cb%3E", nil).Body.String(), "Maintenance requests") {
		t.Error("unknown code broke the page")
	}
	p.failWith = &coreclient.APIError{Status: 403, Code: "forbidden"}
	if rec := send(h, http.MethodGet, "/property", nil); rec.Code != 200 {
		t.Errorf("module off page %d", rec.Code)
	}
}

func TestPropertyMissingAndRoutes(t *testing.T) {
	h, _ := signedIn(t, "admin")
	if body := send(h, http.MethodGet, "/property", nil).Body.String(); !strings.Contains(body, "not available") {
		t.Error("an API without property calls not shown as missing")
	}
	hp, _ := signedInProperty(t, "admin")
	for _, path := range []string{"/property/nowhere", "/property/p/x/y"} {
		if rec := send(hp, http.MethodGet, path, nil); rec.Code != 404 {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
}

func TestDollars(t *testing.T) {
	for cents, want := range map[int64]string{0: "$0.00", 5: "$0.05", 150050: "$1,500.50", -1234567: "-$12,345.67", 100000000: "$1,000,000.00"} {
		if got := dollars(cents); got != want {
			t.Errorf("dollars(%d) = %q, want %q", cents, got, want)
		}
	}
	if c, ok := rentCents(""); !ok || c != 0 {
		t.Error("empty rent")
	}
	if _, ok := rentCents("12.345"); ok {
		t.Error("three decimals accepted")
	}
}

const fakeEnded = "6c6c6c6c-0000-4000-8000-0000000000af"

func (p *propertyFake) Arrears(ctx context.Context) ([]coreclient.Arrears, error) {
	if p.failWith != nil {
		return nil, p.failWith
	}
	return []coreclient.Arrears{{Lease: coreclient.ArrearsLease{ID: fakeEnded, UnitID: fakeUnit, ResidentIDs: []string{fakeResident}, EndedOn: "2026-11-01"},
		BalanceCents: 12345}}, nil
}
func (p *propertyFake) WriteOffLease(ctx context.Context, leaseID, on string) error {
	p.log("writeoff:" + leaseID + ":" + on)
	return nil
}

// The Arrears page lists ended leases that owe, with the unit and names,
// and writes one off dated today.
func TestPropertyArrearsPage(t *testing.T) {
	h, p := signedInProperty(t, "admin")
	body := send(h, http.MethodGet, "/property/arrears", nil).Body.String()
	for _, want := range []string{"<h1>Arrears</h1>", "SYNTH &lt;Court&gt;, 2B", "SYNTH &lt;Ada&gt; Example", "2026-11-01", "$123.45", "Write off"} {
		if !strings.Contains(body, want) {
			t.Errorf("arrears page lacks %q", want)
		}
	}
	rec := send(h, http.MethodPost, "/property/arrears/"+fakeEnded+"/write-off", nil)
	if last(p.calls) != "writeoff:"+fakeEnded+":2026-11-23" || !strings.Contains(rec.Header().Get("Location"), "notice=writeoff") {
		t.Errorf("write off %q %q", last(p.calls), rec.Header().Get("Location"))
	}
	p.failWith = &coreclient.APIError{Status: http.StatusForbidden}
	if body := send(h, http.MethodGet, "/property/arrears", nil).Body.String(); !strings.Contains(body, "Only the administrator") {
		t.Error("a refused read shows no reason")
	}
}
