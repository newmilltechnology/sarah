package schedsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
)

func TestListShowsWhatEachRoleMaySee(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	own := newAppt(apptOwnID, clinOwnUser, activeClient, base, scheduling.Booked, "")
	other := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(time.Hour), scheduling.Booked, "")
	for _, a := range []scheduling.Appointment{own, other} {
		if err := f.store.Put(a); err != nil {
			t.Fatal(err)
		}
	}
	from, to := base.Add(-time.Hour), base.Add(5*time.Hour)

	full, busy, err := f.svc.List(ctx, actor(authz.RoleAdmin, adminUser), ListAll, from, to)
	if err != nil || len(full) != 2 || len(busy) != 0 {
		t.Fatalf("admin List = %d full, %d busy, %v; want 2, 0", len(full), len(busy), err)
	}
	full, busy, err = f.svc.List(ctx, actor(authz.RoleClinician, clinOwnUser), ListAll, from, to)
	if err != nil || len(full) != 1 || full[0].ID != apptOwnID || len(busy) != 1 {
		t.Fatalf("clinician List = %v, %v, %v; want their own in full and one busy block", full, busy, err)
	}
	full, _, err = f.svc.List(ctx, actor(authz.RoleFrontDesk, frontDeskUser), clinOtherUser, from, to)
	if err != nil || len(full) != 1 || full[0].ID != apptColleagueID {
		t.Fatalf("front desk List for one clinician = %v, %v", full, err)
	}
	if _, _, err := f.svc.List(ctx, actor(authz.RoleAdmin, adminUser), ListAll, to, from); !errors.Is(err, ErrInvalid) {
		t.Fatalf("backwards range = %v; want ErrInvalid", err)
	}
	if _, _, err := f.svc.List(ctx, actor(authz.RoleAdmin, adminUser), ListAll, from, from.Add(MaxListSpan+time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too long a range = %v; want ErrInvalid", err)
	}
	if _, _, err := f.svc.List(ctx, disabledActor(authz.RoleAdmin, adminUser), ListAll, from, to); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled actor = %v; want ErrNotFound", err)
	}
	all, _ := f.auditStore.All(ctx, tenantID)
	if len(all) != 6 {
		t.Fatalf("audit events = %d; want one per call", len(all))
	}
	for _, e := range all {
		if e.Action != auditActionList || e.ObjectID == activeClient {
			t.Errorf("list audited as %+v", e)
		}
	}
}
