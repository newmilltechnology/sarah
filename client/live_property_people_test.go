//go:build !assembly || m_property

package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"newmill-platform/client/coreclient"
)

const (
	fakeResident  = "6c6c6c6c-0000-4000-8000-0000000000b1"
	fakeResident2 = "6c6c6c6c-0000-4000-8000-0000000000b2"
	fakeLease     = "6c6c6c6c-0000-4000-8000-0000000000b3"
	fakeCharge    = "6c6c6c6c-0000-4000-8000-0000000000b4"
)

func (p *propertyFake) PropertyResidents(ctx context.Context) ([]coreclient.PropertyResident, error) {
	return []coreclient.PropertyResident{
		{ID: fakeResident, FirstName: "SYNTH <Ada>", LastName: "Example", Email: "synth-ada@example.com", EmailOK: true},
		{ID: fakeResident2, FirstName: "Former", LastName: "resident", Archived: true, Erased: true},
	}, nil
}
func (p *propertyFake) CreatePropertyResident(ctx context.Context, r coreclient.PropertyResident) (coreclient.PropertyResident, error) {
	p.log("resident:" + r.FirstName + ":" + r.Email + ":" + strconv.FormatBool(r.EmailOK) + ":" + strconv.FormatBool(r.SMSOK))
	return r, nil
}
func (p *propertyFake) UpdatePropertyResident(ctx context.Context, r coreclient.PropertyResident) (coreclient.PropertyResident, error) {
	p.log("residentupdate:" + r.ID + ":" + r.FirstName + ":" + strconv.FormatBool(r.Archived))
	return r, nil
}
func (p *propertyFake) PropertyLeases(ctx context.Context) ([]coreclient.PropertyLease, error) {
	l, _ := p.GetPropertyLease(ctx, fakeLease)
	return []coreclient.PropertyLease{l}, nil
}
func (p *propertyFake) GetPropertyLease(ctx context.Context, id string) (coreclient.PropertyLease, error) {
	return coreclient.PropertyLease{ID: fakeLease, UnitID: fakeUnit, ResidentIDs: []string{fakeResident}, Start: "2026-09-15",
		RentCents: 150000, DepositCents: 150000, DueDay: 1, Status: "active"}, nil
}
func (p *propertyFake) CreatePropertyLease(ctx context.Context, l coreclient.PropertyLease) (coreclient.PropertyLease, error) {
	p.log("lease:" + l.UnitID + ":" + strings.Join(l.ResidentIDs, ",") + ":" + l.Start + ":" + l.End + ":" + dollars(l.RentCents) + ":" + dollars(l.DepositCents) + ":" + strconv.Itoa(l.DueDay))
	l.ID = fakeLease
	return l, nil
}
func (p *propertyFake) ActivatePropertyLease(ctx context.Context, id string) (coreclient.PropertyLease, error) {
	p.log("activate:" + id)
	return coreclient.PropertyLease{}, nil
}
func (p *propertyFake) EndPropertyLease(ctx context.Context, id, on string) (coreclient.PropertyLease, error) {
	p.log("end:" + id + ":" + on)
	return coreclient.PropertyLease{}, nil
}
func (p *propertyFake) PropertyLedger(ctx context.Context, leaseID string) (coreclient.LeaseLedger, error) {
	return coreclient.LeaseLedger{Charges: []coreclient.LeaseCharge{{ID: fakeCharge, Kind: "late_fee", AmountCents: 2500, DueOn: "2026-11-06"}},
		Payments:     []coreclient.LeasePayment{{ID: "pay", ResidentID: fakeResident, AmountCents: 1000, Method: "check", Status: "succeeded"}},
		BalanceCents: 1500}, nil
}
func (p *propertyFake) AddLeaseCharge(ctx context.Context, leaseID, kind string, cents int64, dueOn string) error {
	p.log("charge:" + leaseID + ":" + kind + ":" + strconv.FormatInt(cents, 10) + ":" + dueOn)
	return nil
}
func (p *propertyFake) VoidLeaseCharge(ctx context.Context, chargeID string) error {
	p.log("void:" + chargeID)
	return nil
}
func (p *propertyFake) RecordLeasePayment(ctx context.Context, leaseID, residentID string, cents int64, method string) error {
	p.log("pay:" + leaseID + ":" + residentID + ":" + strconv.FormatInt(cents, 10) + ":" + method)
	return nil
}

func TestResidentsAndLeasesPages(t *testing.T) {
	h, p := signedInProperty(t, "admin")
	loc := func(rec interface{ Header() http.Header }) string { return rec.Header().Get("Location") }

	body := send(h, http.MethodGet, "/property/residents", nil).Body.String()
	for _, want := range []string{"SYNTH &lt;Ada&gt; Example", "synth-ada@example.com", "SYNTH &lt;Court&gt;, 2B", "Former resident", "erased", "Add a resident"} {
		if !strings.Contains(body, want) {
			t.Errorf("residents page lacks %q", want)
		}
	}
	rec := send(h, http.MethodPost, "/property/residents", url.Values{"first_name": {"SYNTH Bo"}, "last_name": {"Example"}, "email": {"synth-bo@example.com"}, "email_ok": {"on"}})
	if last(p.calls) != "resident:SYNTH Bo:synth-bo@example.com:true:false" || !strings.Contains(loc(rec), "notice=resident") {
		t.Errorf("add resident %q %q", last(p.calls), loc(rec))
	}
	if body := send(h, http.MethodGet, "/property/residents?edit="+fakeResident, nil).Body.String(); !strings.Contains(body, `value="synth-ada@example.com"`) {
		t.Error("edit form not filled")
	}
	if body := send(h, http.MethodGet, "/property/residents?edit="+fakeResident2, nil).Body.String(); strings.Contains(body, "Edit Former") {
		t.Error("an erased resident offered for editing")
	}
	rec = send(h, http.MethodPost, "/property/residents/"+fakeResident, url.Values{"first_name": {"SYNTH Ada"}, "last_name": {"Example"}, "archive": {"on"}})
	if last(p.calls) != "residentupdate:"+fakeResident+":SYNTH Ada:true" || !strings.Contains(loc(rec), "notice=rarchived") {
		t.Errorf("archive %q %q", last(p.calls), loc(rec))
	}

	body = send(h, http.MethodGet, "/property/leases", nil).Body.String()
	for _, want := range []string{"Write a lease", "$1,500.00", "started", `name="resident_id" value="` + fakeResident + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("leases page lacks %q", want)
		}
	}
	if strings.Contains(body, `value="`+fakeResident2+`"`) {
		t.Error("a former resident offered for a lease")
	}
	rec = send(h, http.MethodPost, "/property/leases", url.Values{"unit_id": {fakeUnit}, "resident_id": {fakeResident}, "start": {"2026-12-01"}, "rent": {"1,450"}, "deposit": {"1450.00"}, "due_day": {"5"}})
	if last(p.calls) != "lease:"+fakeUnit+":"+fakeResident+":2026-12-01::$1,450.00:$1,450.00:5" || loc(rec) != "/property/leases/"+fakeLease+"?notice=lease" {
		t.Errorf("lease %q %q", last(p.calls), loc(rec))
	}
	for _, bad := range []url.Values{
		{"unit_id": {fakeUnit}, "start": {"2026-12-01"}, "rent": {"1450"}},
		{"unit_id": {fakeUnit}, "resident_id": {fakeResident}, "start": {"soon"}, "rent": {"1450"}},
		{"unit_id": {fakeUnit}, "resident_id": {fakeResident}, "start": {"2026-12-01"}, "rent": {"lots"}},
	} {
		if rec := send(h, http.MethodPost, "/property/leases", bad); !strings.Contains(loc(rec), "error=invalid") {
			t.Errorf("bad lease %v went to %q", bad, loc(rec))
		}
	}

	body = send(h, http.MethodGet, "/property/leases/"+fakeLease, nil).Body.String()
	for _, want := range []string{"Owes $15.00", "late fee", "$25.00", "$10.00", "End lease", "Void", "Record a payment"} {
		if !strings.Contains(body, want) {
			t.Errorf("lease page lacks %q", want)
		}
	}
	send(h, http.MethodPost, "/property/leases/"+fakeLease+"/end", url.Values{"on": {"2026-11-30"}})
	if last(p.calls) != "end:"+fakeLease+":2026-11-30" {
		t.Errorf("end %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/leases/"+fakeLease+"/activate", nil)
	if last(p.calls) != "activate:"+fakeLease {
		t.Errorf("activate %q", last(p.calls))
	}
	send(h, http.MethodPost, "/property/leases/"+fakeLease+"/charges", url.Values{"kind": {"adjustment"}, "amount": {"5"}, "due_on": {"2026-11-23"}, "credit": {"on"}})
	if last(p.calls) != "charge:"+fakeLease+":adjustment:-500:2026-11-23" {
		t.Errorf("charge %q", last(p.calls))
	}
	rec = send(h, http.MethodPost, "/property/leases/"+fakeLease+"/charges/"+fakeCharge+"/void", nil)
	if last(p.calls) != "void:"+fakeCharge || loc(rec) != "/property/leases/"+fakeLease+"?notice=voided" {
		t.Errorf("void %q %q", last(p.calls), loc(rec))
	}
	send(h, http.MethodPost, "/property/leases/"+fakeLease+"/payments", url.Values{"resident_id": {fakeResident}, "amount": {"1500"}, "method": {"check"}})
	if last(p.calls) != "pay:"+fakeLease+":"+fakeResident+":150000:check" {
		t.Errorf("pay %q", last(p.calls))
	}
	if rec := send(h, http.MethodPost, "/property/leases/"+fakeLease+"/payments", url.Values{"amount": {"1500"}, "method": {"card"}}); !strings.Contains(loc(rec), "error=invalid") {
		t.Error("a card payment accepted from the desk")
	}
	if c := send(h, http.MethodGet, "/property/leases/"+fakeLease+"/nope", nil).Code; c != http.StatusNotFound {
		t.Errorf("unknown path %d", c)
	}
}

// A clinician-like role sees the lists but no forms.
func TestResidentsPagesReadOnly(t *testing.T) {
	h, _ := signedInProperty(t, "clinician")
	if body := send(h, http.MethodGet, "/property/residents", nil).Body.String(); strings.Contains(body, "Add a resident") || strings.Contains(body, "?edit=") {
		t.Error("forms shown to a read-only role")
	}
	if body := send(h, http.MethodGet, "/property/leases/"+fakeLease, nil).Body.String(); strings.Contains(body, "Record a payment") || strings.Contains(body, "Void") {
		t.Error("ledger forms shown to a read-only role")
	}
}
