package propsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// The request flow v2: pending until the administrator approves and
// assigns, or declines with a reason; emergencies start open; vendors are
// the administrator's to keep.
func TestRequestFlowV2(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	open := func(emergency bool) property.Request {
		t.Helper()
		r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, Category: property.Plumbing,
			Priority: property.Normal, Summary: "SYNTH drip", Emergency: emergency})
		if err != nil {
			t.Fatalf("OpenRequest: %v", err)
		}
		return r
	}

	// Vendors: admin only; an archived vendor takes no new work.
	if _, err := f.svc.CreateVendor(ctx, desk, VendorInput{Name: "SYNTH Pipes Co", Trade: property.Plumbing}); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk added a vendor: %v", err)
	}
	v, err := f.svc.CreateVendor(ctx, admin, VendorInput{Name: "SYNTH Pipes Co", Trade: property.Plumbing, Phone: "+15555550100"})
	if err != nil {
		t.Fatalf("CreateVendor: %v", err)
	}
	if _, err := f.svc.CreateVendor(ctx, admin, VendorInput{Name: "SYNTH", Trade: "roofing"}); code(err) != phiguard.ErrInvalid {
		t.Errorf("unknown trade: %v", err)
	}
	if list, err := f.svc.ListVendors(ctx, desk); err != nil || len(list) != 1 {
		t.Errorf("ListVendors = %d %v", len(list), err)
	}

	// Approve to a vendor.
	r := open(false)
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved with no one assigned: %v", err)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk, VendorID: v.ID}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved to two: %v", err)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved to a user who is not a tech: %v", err)
	}
	r, err = f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{VendorID: v.ID})
	if err != nil || r.Status != property.Open || r.AssigneeVendorID != v.ID {
		t.Fatalf("approve: %+v %v", r, err)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{VendorID: v.ID}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved twice: %v", err)
	}
	// Reassign to a tech.
	f.store.AddStaff(synthTenant, synthDesk)
	r, err = f.svc.AssignRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk})
	if err != nil || r.AssigneeUserID != synthDesk || r.AssigneeVendorID != "" {
		t.Fatalf("assign: %+v %v", r, err)
	}
	// An archived vendor is refused.
	if _, err := f.svc.UpdateVendor(ctx, admin, v.ID, VendorInput{Name: v.Name, Trade: v.Trade, Archived: true}); err != nil {
		t.Fatalf("archive vendor: %v", err)
	}
	if _, err := f.svc.AssignRequest(ctx, admin, r.ID, Assignee{VendorID: v.ID}); code(err) != phiguard.ErrInvalid {
		t.Errorf("assigned to an archived vendor: %v", err)
	}

	// Decline with a reason; it is closed.
	d := open(false)
	if _, err := f.svc.DeclineRequest(ctx, admin, d.ID, ""); code(err) != phiguard.ErrInvalid {
		t.Errorf("declined with no reason: %v", err)
	}
	d, err = f.svc.DeclineRequest(ctx, admin, d.ID, "SYNTH a resident repair")
	if err != nil || d.Status != property.Declined || d.ClosedAt == nil {
		t.Fatalf("decline: %+v %v", d, err)
	}
	if _, err := f.svc.AssignRequest(ctx, admin, d.ID, Assignee{UserID: synthDesk}); code(err) != phiguard.ErrInvalid {
		t.Errorf("assigned a declined request: %v", err)
	}

	// An emergency skips approval.
	e := open(true)
	if e.Status != property.Open || !e.Emergency {
		t.Fatalf("emergency: %+v", e)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, e.ID, Assignee{UserID: synthDesk}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved an emergency: %v", err)
	}
	if _, err := f.svc.AssignRequest(ctx, admin, e.ID, Assignee{UserID: synthDesk}); err != nil {
		t.Errorf("assign emergency: %v", err)
	}
	// Another tenant sees none of it.
	if _, err := f.svc.GetRequest(ctx, stray, e.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("stray read: %v", err)
	}
	chain(t, f.log)
}
