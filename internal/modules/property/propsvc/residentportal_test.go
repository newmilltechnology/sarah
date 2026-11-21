package propsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// A resident finds themselves by email or phone, sees only their own
// active lease and requests, and opens requests only on their own unit;
// they lose the portal when the lease ends.
func TestResidentPortal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	ada := ResidentRef{TenantID: synthTenant, ResidentID: w.r1.ID}

	for _, c := range []struct{ channel, addr string }{{"email", "SYNTH-ADA@example.com"}, {"sms", "+12025550101"}, {"sms", "12025550101"}, {"sms", "2025550101"}} {
		if id, ok, err := f.svc.FindResident(ctx, synthTenant, c.channel, c.addr); err != nil || !ok || id != w.r1.ID {
			t.Errorf("find %s %s: %s %v %v", c.channel, c.addr, id, ok, err)
		}
	}
	for _, c := range []struct{ channel, addr string }{{"email", "synth-nobody@example.com"}, {"sms", "+12025550199"}, {"email", ""}, {"fax", "synth-ada@example.com"}} {
		if _, ok, _ := f.svc.FindResident(ctx, synthTenant, c.channel, c.addr); ok {
			t.Errorf("found %s %s", c.channel, c.addr)
		}
	}
	if _, ok, _ := f.svc.FindResident(ctx, synthOther, "email", "synth-ada@example.com"); ok {
		t.Error("found in another business")
	}

	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.OtherFee, payments.Dollars(2500), date(2026, 11, 1)); err != nil {
		t.Fatal(err)
	}
	h, err := f.svc.ResidentHomePage(ctx, ada)
	if err != nil || h.FirstName != w.r1.FirstName || len(h.Leases) != 1 || h.Leases[0].UnitLabel != w.unit.Label || h.Leases[0].Balance.Cents <= 0 {
		t.Fatalf("home %+v %v", h, err)
	}

	// Requests: own unit only; emergencies start open.
	other, err := f.svc.CreateUnit(ctx, admin, w.prop.ID, UnitInput{Label: "3C", MarketRent: payments.Dollars(0)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ResidentOpenRequest(ctx, ada, PortalRequestInput{UnitID: other.ID, Category: property.Plumbing, Summary: "SYNTH drip"}); code(err) != phiguard.ErrInvalid {
		t.Errorf("request on another unit: %v", err)
	}
	q, err := f.svc.ResidentOpenRequest(ctx, ada, PortalRequestInput{UnitID: w.unit.ID, Category: property.Plumbing, Summary: "SYNTH drip"})
	if err != nil || q.Status != property.Pending || q.ResidentID != w.r1.ID {
		t.Fatalf("request %+v %v", q, err)
	}
	e, err := f.svc.ResidentOpenRequest(ctx, ada, PortalRequestInput{UnitID: w.unit.ID, Category: property.Plumbing, Summary: "SYNTH flood", Emergency: true})
	if err != nil || e.Status != property.Open || e.Priority != property.Urgent {
		t.Fatalf("emergency %+v %v", e, err)
	}
	if _, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, Category: property.Pest, Priority: property.Low, Summary: "SYNTH office note"}); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ResidentRequests(ctx, ada)
	if err != nil || len(list) != 2 {
		t.Fatalf("requests %d %v", len(list), err)
	}

	// Moving out ends the portal.
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 11, 30)); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.svc.ResidentActive(ctx, synthTenant, w.r1.ID); err != nil || ok {
		t.Errorf("active after move out: %v %v", ok, err)
	}
	if _, err := f.svc.ResidentHomePage(ctx, ada); code(err) != phiguard.ErrForbidden {
		t.Errorf("home after move out: %v", err)
	}
	if _, ok, _ := f.svc.FindResident(ctx, synthTenant, "email", "synth-ada@example.com"); ok {
		t.Error("found after move out")
	}
	events := chain(t, f.log)
	for _, want := range [][2]string{{ActionPortalRead, OutcomeAllowed}, {ActionPortalRequest, OutcomeAllowed}, {ActionPortalRequest, OutcomeDenied}, {ActionPortalRead, OutcomeDenied}} {
		if !has(events, want[0], want[1]) {
			t.Errorf("no audit %s %s", want[0], want[1])
		}
	}
}

// Two current residents sharing an address find no one.
func TestFindResidentShared(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if _, err := f.svc.UpdateResident(ctx, desk, w.r2.ID, ResidentInput{FirstName: w.r2.FirstName, LastName: w.r2.LastName, Email: "synth-ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.svc.FindResident(ctx, synthTenant, "email", "synth-ada@example.com"); ok {
		t.Error("a shared address found someone")
	}
}
