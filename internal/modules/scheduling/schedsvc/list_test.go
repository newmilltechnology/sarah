package schedsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
	"newmill-platform/internal/modules/scheduling/schedapi"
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

func TestListLayerRuleShowsMoreInFull(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	other := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(time.Hour), scheduling.Booked, "")
	if err := f.store.Put(other); err != nil {
		t.Fatal(err)
	}
	from, to := base.Add(-time.Hour), base.Add(5*time.Hour)
	layer := schedapi.NewLayer()
	if err := layer.RegisterAccessRule(func(a authz.Actor, act access.Action, appt scheduling.Appointment) bool {
		return act == access.View && a.UserID == clinOwnUser && appt.ID == apptColleagueID
	}); err != nil {
		t.Fatal(err)
	}
	f.svc.UseLayer(layer)
	full, busy, err := f.svc.List(ctx, actor(authz.RoleClinician, clinOwnUser), ListAll, from, to)
	if err != nil || len(full) != 1 || full[0].ID != apptColleagueID || len(busy) != 0 {
		t.Fatalf("clinician List with a layer rule = %v, %v, %v; want the colleague's in full", full, busy, err)
	}
	if _, _, err := f.svc.List(ctx, disabledActor(authz.RoleClinician, clinOwnUser), ListAll, from, to); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled clinician with a layer rule = %v; want ErrNotFound", err)
	}
}

// A suite role (here a trainer) sees and works only the appointments whose
// StaffID is its own: no busy blocks, and someone else's is not found.
func TestSuiteRoleWorksOnlyItsOwn(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	own := newAppt(apptOwnID, clinOwnUser, activeClient, base, scheduling.Booked, "")
	other := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(time.Hour), scheduling.Booked, "")
	for _, a := range []scheduling.Appointment{own, other} {
		if err := f.store.Put(a); err != nil {
			t.Fatal(err)
		}
	}
	trainer := actor(authz.RoleTrainer, clinOwnUser)
	full, busy, err := f.svc.List(ctx, trainer, ListAll, base.Add(-time.Hour), base.Add(5*time.Hour))
	if err != nil || len(full) != 1 || full[0].ID != apptOwnID || len(busy) != 0 {
		t.Fatalf("trainer List = %v, %v, %v; want only their own, no busy blocks", full, busy, err)
	}
	if _, err := f.svc.MarkAttendance(ctx, trainer, apptOwnID, true); err != nil {
		t.Fatalf("trainer marks their own: %v", err)
	}
	if _, err := f.svc.Cancel(ctx, trainer, apptColleagueID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("trainer cancels another's = %v; want ErrNotFound", err)
	}
	if _, _, err := f.svc.List(ctx, actor(authz.RoleMaintenanceTech, clinOwnUser), ListAll, base, base.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("maintenance tech List = %v; want ErrNotFound", err)
	}
}
