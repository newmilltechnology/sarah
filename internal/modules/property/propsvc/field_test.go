package propsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

const (
	synthTech    = "7e7e7e7e-0000-4000-8000-0000000000e1"
	synthTech2   = "7e7e7e7e-0000-4000-8000-0000000000e2"
	synthVendorU = "7e7e7e7e-0000-4000-8000-0000000000b1"
)

// Field workers see and move only the approved jobs assigned to them or
// their vendor, and nothing else in the module.
func TestFieldWorkers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	tech := actor(synthTech, authz.RoleMaintenanceTech)
	tech2 := actor(synthTech2, authz.RoleMaintenanceTech)
	vend := actor(synthVendorU, authz.RoleVendor)
	f.store.AddStaff(synthTenant, synthTech)
	f.store.AddStaff(synthTenant, synthTech2)
	f.store.AddVendorUser(synthTenant, synthVendorU)

	v, err := f.svc.CreateVendor(ctx, admin, VendorInput{Name: "SYNTH Pipes Co", Trade: property.Plumbing})
	if err != nil {
		t.Fatal(err)
	}
	open := func(summary string, emergency bool) property.Request {
		t.Helper()
		r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, ResidentID: w.r1.ID, Category: property.Plumbing,
			Priority: property.Normal, Summary: summary, Emergency: emergency})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	mine := open("SYNTH drip", false)
	if _, err := f.svc.ApproveRequest(ctx, admin, mine.ID, Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}
	theirs := open("SYNTH leak", false)
	if _, err := f.svc.ApproveRequest(ctx, admin, theirs.ID, Assignee{UserID: synthTech2}); err != nil {
		t.Fatal(err)
	}
	waiting := open("SYNTH waiting", false) // pending, assigned to no one
	toVendor := open("SYNTH flood", true)
	if _, err := f.svc.AssignRequest(ctx, admin, toVendor.ID, Assignee{VendorID: v.ID}); err != nil {
		t.Fatal(err)
	}

	// The tech's list holds only their job, with where it is and no resident.
	jobs, err := f.svc.MyJobs(ctx, tech)
	if err != nil || len(jobs) != 1 || jobs[0].ID != mine.ID || !jobs[0].AssignedToUser {
		t.Fatalf("tech jobs %+v %v", jobs, err)
	}
	if j := jobs[0]; j.UnitLabel != w.unit.Label || j.Street != w.prop.Street || j.PropertyName != w.prop.Name {
		t.Errorf("job location %+v", j)
	}
	for _, id := range []string{theirs.ID, waiting.ID, toVendor.ID, "not-a-uuid", synthAdmin} {
		if _, err := f.svc.MyJob(ctx, tech, id); code(err) != phiguard.ErrNotFound {
			t.Errorf("tech read %s: %v", id, err)
		}
	}

	// Moves: start, then done; nothing else.
	for _, to := range []property.RequestStatus{property.Scheduled, property.Cancelled, property.Declined, property.Open} {
		if _, err := f.svc.MoveMyJob(ctx, tech, mine.ID, to); code(err) != phiguard.ErrInvalid {
			t.Errorf("tech moved to %s: %v", to, err)
		}
	}
	if _, err := f.svc.MoveMyJob(ctx, tech, theirs.ID, property.InProgress); code(err) != phiguard.ErrNotFound {
		t.Errorf("tech moved another's job: %v", err)
	}
	if j, err := f.svc.MoveMyJob(ctx, tech, mine.ID, property.InProgress); err != nil || j.Status != property.InProgress {
		t.Fatalf("start %+v %v", j, err)
	}
	if j, err := f.svc.MoveMyJob(ctx, tech, mine.ID, property.Done); err != nil || j.Status != property.Done || j.ClosedAt == nil {
		t.Fatalf("done %+v %v", j, err)
	}
	if jobs, _ := f.svc.MyJobs(ctx, tech); len(jobs) != 0 {
		t.Errorf("finished job still listed: %d", len(jobs))
	}
	if _, err := f.svc.MyJob(ctx, tech, mine.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("finished job readable: %v", err)
	}

	// A vendor user with no link sees nothing; once linked, the vendor's jobs.
	if _, err := f.svc.MyJobs(ctx, vend); code(err) != phiguard.ErrForbidden {
		t.Errorf("unlinked vendor user: %v", err)
	}
	if err := f.svc.AddVendorMember(ctx, desk, v.ID, synthVendorU); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk linked a member: %v", err)
	}
	if err := f.svc.AddVendorMember(ctx, admin, v.ID, synthTech); code(err) != phiguard.ErrInvalid {
		t.Errorf("linked a tech as a vendor member: %v", err)
	}
	if err := f.svc.AddVendorMember(ctx, admin, v.ID, synthVendorU); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddVendorMember(ctx, admin, v.ID, synthVendorU); code(err) != phiguard.ErrInvalid {
		t.Errorf("linked twice: %v", err)
	}
	if ms, err := f.svc.VendorMembers(ctx, admin, v.ID); err != nil || len(ms) != 1 || ms[0] != synthVendorU {
		t.Errorf("members %v %v", ms, err)
	}
	jobs, err = f.svc.MyJobs(ctx, vend)
	if err != nil || len(jobs) != 1 || jobs[0].ID != toVendor.ID || jobs[0].AssignedToUser || !jobs[0].Emergency {
		t.Fatalf("vendor jobs %+v %v", jobs, err)
	}
	if _, err := f.svc.MyJob(ctx, vend, theirs.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("vendor read a tech's job: %v", err)
	}
	// An archived vendor's users lose their jobs.
	if _, err := f.svc.UpdateVendor(ctx, admin, v.ID, VendorInput{Name: v.Name, Trade: v.Trade, Archived: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MyJobs(ctx, vend); code(err) != phiguard.ErrForbidden {
		t.Errorf("archived vendor's user: %v", err)
	}
	if _, err := f.svc.UpdateVendor(ctx, admin, v.ID, VendorInput{Name: v.Name, Trade: v.Trade}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveVendorMember(ctx, admin, synthVendorU); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MyJobs(ctx, vend); code(err) != phiguard.ErrForbidden {
		t.Errorf("removed member: %v", err)
	}

	// Field workers get nothing else: the core denies their roles.
	if _, err := f.svc.ListRequests(ctx, tech, false); err == nil {
		t.Error("tech listed every request")
	}
	if _, err := f.svc.GetResident(ctx, tech, w.r1.ID); err == nil {
		t.Error("tech read a resident")
	}
	if _, err := f.svc.MoveRequest(ctx, tech, theirs.ID, RequestMove{To: property.Done}); err == nil {
		t.Error("tech used the office move")
	}
	// Office roles cannot use the field calls, and neither can a worker
	// without MFA, a disabled one or one with the module off.
	for _, a := range []authz.Actor{admin, desk, {TenantID: synthTenant, UserID: synthTech, Role: authz.RoleMaintenanceTech},
		{TenantID: synthTenant, UserID: synthTech, Role: authz.RoleMaintenanceTech, MFAVerified: true, Disabled: true}} {
		if _, err := f.svc.MyJobs(ctx, a); code(err) != phiguard.ErrForbidden {
			t.Errorf("%+v listed jobs: %v", a, err)
		}
	}
	f.cfg.c.Enabled = false
	if _, err := f.svc.MyJobs(ctx, tech2); code(err) != phiguard.ErrForbidden {
		t.Errorf("module off: %v", err)
	}
	events := chain(t, f.log)
	for _, want := range [][2]string{{ActionJobRead, OutcomeAllowed}, {ActionJobRead, OutcomeDenied}, {ActionJobMove, OutcomeAllowed},
		{ActionJobMove, OutcomeDenied}, {ActionVendorMemberAdd, OutcomeAllowed}, {ActionVendorMemberRemove, OutcomeAllowed}} {
		if !has(events, want[0], want[1]) {
			t.Errorf("no audit %s %s", want[0], want[1])
		}
	}
}
