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

const fakeItem = "6c6c6c6c-0000-4000-8000-0000000000b5"

func (p *propertyFake) PropertyDeposit(ctx context.Context, leaseID string) (coreclient.DepositStatement, error) {
	l, _ := p.GetPropertyLease(ctx, leaseID)
	d := coreclient.DepositStatement{Lease: l, HeldCents: 150000, DeductionsCents: 12500, BalanceCents: 5000, ResultCents: 132500,
		Items: []coreclient.DepositItem{{ID: fakeItem, Description: "SYNTH <carpet> cleaning", AmountCents: 12500}, {ID: "v", Description: "SYNTH gone", AmountCents: 99, Voided: true}}}
	if p.depositSettled {
		d.Lease.Status, d.Lease.EndedOn = "ended", "2026-11-30"
		d.SettledOn, d.BalanceCents = "2026-12-05", -132500
	}
	return d, nil
}
func (p *propertyFake) AddDepositItem(ctx context.Context, leaseID, description string, cents int64) error {
	p.log("ditem:" + leaseID + ":" + description + ":" + strconv.FormatInt(cents, 10))
	return nil
}
func (p *propertyFake) VoidDepositItem(ctx context.Context, itemID string) error {
	p.log("dvoid:" + itemID)
	return nil
}
func (p *propertyFake) SettleDeposit(ctx context.Context, leaseID, on string) error {
	p.log("settle:" + leaseID + ":" + on)
	return nil
}
func (p *propertyFake) RecordDepositRefund(ctx context.Context, leaseID, on string) error {
	p.log("drefund:" + leaseID + ":" + on)
	return nil
}

func TestDepositStatementPage(t *testing.T) {
	h, p := signedInProperty(t, "admin")
	base := "/property/leases/" + fakeLease + "/deposit"
	if body := send(h, http.MethodGet, "/property/leases/"+fakeLease, nil).Body.String(); !strings.Contains(body, `href="`+base+`"`) {
		t.Error("lease page has no statement link")
	}
	body := send(h, http.MethodGet, base, nil).Body.String()
	for _, want := range []string{"Security deposit statement", "Deposit held", "$1,500.00", "Less: SYNTH &lt;carpet&gt; cleaning", "-$125.00",
		"Less: unpaid rent and charges", "-$50.00", "Refund due to you", "$1,325.00", "Draft", "Add deduction", "Take off", "settled after the lease ends"} {
		if !strings.Contains(body, want) {
			t.Errorf("statement lacks %q", want)
		}
	}
	if strings.Contains(body, "Less: SYNTH gone") || strings.Contains(body, "Settle deposit today") {
		t.Error("voided item on the statement, or settle offered on a started lease")
	}
	rec := send(h, http.MethodPost, base+"/items", url.Values{"description": {"SYNTH paint"}, "amount": {"80"}})
	if last(p.calls) != "ditem:"+fakeLease+":SYNTH paint:8000" || rec.Header().Get("Location") != base+"?notice=item" {
		t.Errorf("item %q %q", last(p.calls), rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, base+"/items", url.Values{"description": {" "}, "amount": {"80"}}); !strings.Contains(rec.Header().Get("Location"), "error=invalid") {
		t.Error("empty deduction accepted")
	}
	send(h, http.MethodPost, base+"/items/"+fakeItem+"/void", nil)
	if last(p.calls) != "dvoid:"+fakeItem {
		t.Errorf("void %q", last(p.calls))
	}
	send(h, http.MethodPost, base+"/settle", nil)
	if last(p.calls) != "settle:"+fakeLease+":2026-11-23" {
		t.Errorf("settle %q", last(p.calls))
	}
	p.depositSettled = true
	body = send(h, http.MethodGet, base, nil).Body.String()
	if !strings.Contains(body, "Settled 2026-12-05") || !strings.Contains(body, "Refund sent today") || strings.Contains(body, "Add deduction") || strings.Contains(body, "unpaid rent") {
		t.Error("settled statement")
	}
	send(h, http.MethodPost, base+"/refund", nil)
	if last(p.calls) != "drefund:"+fakeLease+":2026-11-23" {
		t.Errorf("refund %q", last(p.calls))
	}
	if c := send(h, http.MethodPost, base+"/nope", nil).Code; c != http.StatusNotFound {
		t.Errorf("unknown post %d", c)
	}
}

func TestDepositStatementDeskCannotSettle(t *testing.T) {
	h, p := signedInProperty(t, "front_desk")
	p.depositSettled = false
	if body := send(h, http.MethodGet, "/property/leases/"+fakeLease+"/deposit", nil).Body.String(); !strings.Contains(body, "Add deduction") || strings.Contains(body, "Settle deposit") || strings.Contains(body, "Refund sent") {
		t.Error("desk statement page")
	}
}
