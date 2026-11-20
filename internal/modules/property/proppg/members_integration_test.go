package proppg

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/tenancy"
)

// Vendor members and the field worker's job list, against PostgreSQL.
func TestVendorMembersLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB
	tech, vendUser, vendUserB := newID(t), newID(t), newID(t)
	addUser := func(tenant, id, role string) {
		t.Helper()
		if err := tenancy.WithTenant(ctx, e.owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
				VALUES ($1::uuid, $2::uuid, $3, 'SYNTH user', $4, 'SYNTH-unusable-hash', true)`, id, tenant, "synth-"+id[:8]+"@example.invalid", role)
			return err
		}); err != nil {
			t.Fatalf("insert synthetic %s: %v", role, err)
		}
	}
	addUser(a, tech, "maintenance_tech")
	addUser(a, vendUser, "vendor")
	addUser(b, vendUserB, "vendor")

	propID, unitID := newID(t), newID(t)
	want(t, "property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	v := property.Vendor{ID: newID(t), TenantID: a, Name: "SYNTH Pipes Co", Trade: property.Plumbing, Synthetic: true, CreatedAt: synthNow}
	want(t, "vendor", s.InsertVendor(ctx, v, e.userA), nil)

	want(t, "member: a tech", s.AddVendorMember(ctx, a, v.ID, tech, e.userA), propsvc.ErrNotFound)
	want(t, "member: other tenant's user", s.AddVendorMember(ctx, a, v.ID, vendUserB, e.userA), propsvc.ErrNotFound)
	want(t, "member: unknown vendor", s.AddVendorMember(ctx, a, newID(t), vendUser, e.userA), propsvc.ErrNotFound)
	want(t, "member", s.AddVendorMember(ctx, a, v.ID, vendUser, e.userA), nil)
	want(t, "member twice", s.AddVendorMember(ctx, a, v.ID, vendUser, e.userA), propsvc.ErrDuplicate)
	if got, err := s.VendorOf(ctx, a, vendUser); err != nil || got != v.ID {
		t.Fatalf("vendor of %q %v", got, err)
	}
	if _, err := s.VendorOf(ctx, b, vendUser); err != propsvc.ErrNotFound {
		t.Fatalf("other tenant sees the link: %v", err)
	}
	if ms, err := s.ListVendorMembers(ctx, a, v.ID); err != nil || len(ms) != 1 || ms[0] != vendUser {
		t.Fatalf("members %v %v", ms, err)
	}
	if ok, err := s.StaffAssignable(ctx, a, tech); err != nil || !ok {
		t.Fatalf("tech assignable %v %v", ok, err)
	}
	if ok, _ := s.StaffAssignable(ctx, a, vendUser); ok {
		t.Fatal("a vendor user is assignable as staff")
	}

	req := func(status property.RequestStatus, user, vendor string) property.Request {
		r := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, Category: property.Plumbing, Priority: property.Normal,
			Summary: "SYNTH job", Status: status, AssigneeUserID: user, AssigneeVendorID: vendor, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
		want(t, "request", s.InsertRequest(ctx, r, e.userA), nil)
		return r
	}
	mine := req(property.Open, tech, "")
	req(property.Pending, "", "")
	theirs := req(property.InProgress, "", v.ID)
	done := req(property.Open, tech, "")
	at := synthNow
	done.Status, done.ClosedAt = property.Done, &at
	want(t, "finish", s.UpdateRequest(ctx, done, property.Open), nil)

	if rs, err := s.ListAssigned(ctx, a, propsvc.Assignee{UserID: tech}); err != nil || len(rs) != 1 || rs[0].ID != mine.ID {
		t.Fatalf("tech's jobs %+v %v", rs, err)
	}
	if rs, err := s.ListAssigned(ctx, a, propsvc.Assignee{UserID: vendUser, VendorID: v.ID}); err != nil || len(rs) != 1 || rs[0].ID != theirs.ID {
		t.Fatalf("vendor's jobs %+v %v", rs, err)
	}
	if rs, _ := s.ListAssigned(ctx, b, propsvc.Assignee{UserID: tech}); len(rs) != 0 {
		t.Fatal("other tenant sees the jobs")
	}
	if rs, _ := s.ListRequests(ctx, a, true); len(rs) != 3 {
		t.Fatalf("open requests %d, want 3 (pending, open, in progress)", len(rs))
	}

	want(t, "remove", s.RemoveVendorMember(ctx, a, vendUser), nil)
	want(t, "remove again", s.RemoveVendorMember(ctx, a, vendUser), propsvc.ErrNotFound)
	if _, err := s.VendorOf(ctx, a, vendUser); err != propsvc.ErrNotFound {
		t.Fatalf("removed link still current: %v", err)
	}
	want(t, "member again after removal", s.AddVendorMember(ctx, a, v.ID, vendUser, e.userA), nil)
}
