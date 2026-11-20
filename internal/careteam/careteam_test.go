package careteam

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Synthetic ids only.
const (
	synthTenant    = "5a5a5a5a-0000-4000-8000-000000000001"
	synthTenantB   = "5a5a5a5a-0000-4000-8000-000000000002"
	synthAdmin     = "5a5a5a5a-0000-4000-8000-0000000000a1"
	synthClinician = "5a5a5a5a-0000-4000-8000-0000000000c1"
	synthClinic2   = "5a5a5a5a-0000-4000-8000-0000000000c2"
	synthClient    = "5a5a5a5a-0000-4000-8000-0000000000d1"
	synthClient2   = "5a5a5a5a-0000-4000-8000-0000000000d2"
	synthClient3   = "5a5a5a5a-0000-4000-8000-0000000000d3"
)

var synthStart = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

func admin() authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
}

// ev is a synthetic allowed care-team event for tenantID at at.
func ev(tenantID, action string, at time.Time) audit.Event {
	return audit.Event{TenantID: tenantID, Action: action, ObjectType: ObjectType, ObjectID: "SYNTH-member",
		Outcome: OutcomeAllowed, Source: "SYNTH-test", At: at}
}

func newService(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	log := audit.NewMemoryStore()
	store := NewMemoryStoreWithChain(log)
	svc, err := NewService(store, audit.NewWriter(log), "SYNTH-test")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	now := synthStart
	svc.clock = func() time.Time { now = now.Add(time.Minute); return now }
	return svc, store, log
}

func events(t *testing.T, log *audit.MemoryStore) []audit.Event {
	t.Helper()
	all, err := log.All(context.Background(), synthTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("audit chain does not verify at %d", bad)
	}
	return all
}

func relay(t *testing.T, store *MemoryStore, want int) {
	t.Helper()
	n, err := audit.NewRelay(store).Run(context.Background(), synthTenant)
	if err != nil || n != want {
		t.Fatalf("relay Run = %d, %v; want %d", n, err, want)
	}
}

func pendingCount(t *testing.T, store *MemoryStore, tenantID string) int {
	t.Helper()
	p, err := store.Pending(context.Background(), tenantID, 0)
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	return len(p)
}

func TestMemoryStoreAddEndList(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	m, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !m.Active() || !m.Pending() || m.ID == "" || !m.StartedAt.Equal(synthStart) {
		t.Fatalf("Add returned %+v", m)
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart)); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("second Add while one is pending = %v; want ErrAlreadyActive", err)
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinic2, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart)); err != nil {
		t.Fatalf("Add for a second clinician: %v", err)
	}
	later := synthStart.Add(time.Hour)
	if err := s.End(ctx, synthTenantB, m.ID, later, ev(synthTenantB, AuditEnd, later)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("End from another clinic = %v; want ErrNotFound", err)
	}
	early := synthStart.Add(-time.Hour)
	if err := s.End(ctx, synthTenant, m.ID, early, ev(synthTenant, AuditEnd, early)); !errors.Is(err, ErrEndBeforeStart) {
		t.Fatalf("End before start = %v; want ErrEndBeforeStart", err)
	}
	if err := s.End(ctx, synthTenant, m.ID, later, ev(synthTenant, AuditEnd, later)); err != nil {
		t.Fatalf("End: %v", err)
	}
	if err := s.End(ctx, synthTenant, m.ID, later, ev(synthTenant, AuditEnd, later)); !errors.Is(err, ErrAlreadyEnded) {
		t.Fatalf("End twice = %v; want ErrAlreadyEnded", err)
	}
	list, err := s.ListActiveForClient(ctx, synthTenant, synthClient)
	if err != nil {
		t.Fatalf("ListActiveForClient: %v", err)
	}
	if len(list) != 1 || list[0].ClinicianID != synthClinic2 || list[0].ActivatedAt != nil {
		t.Fatalf("ListActiveForClient = %+v; want only the second clinician, pending", list)
	}
	again, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, later, ev(synthTenant, AuditAdd, later))
	if err != nil {
		t.Fatalf("Add again after End: %v", err)
	}
	if again.ID == m.ID {
		t.Error("Add again after End reused the ended membership's id")
	}
}

func TestMemoryStoreRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	good := ev(synthTenant, AuditAdd, synthStart)
	for _, bad := range []string{"", "SYNTH-not-a-uuid", "5A5A5A5A-0000-4000-8000-000000000001"} {
		if _, err := s.Add(ctx, newMemberID(t), bad, synthClinician, synthClient, synthStart, good); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Add tenant %q = %v; want ErrInvalidID", bad, err)
		}
		if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, bad, synthStart, good); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Add client %q = %v; want ErrInvalidID", bad, err)
		}
		if err := s.End(ctx, synthTenant, bad, synthStart, good); !errors.Is(err, ErrInvalidID) {
			t.Errorf("End member %q = %v; want ErrInvalidID", bad, err)
		}
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, time.Time{}, good); !errors.Is(err, ErrNoTime) {
		t.Errorf("Add with a zero time = %v; want ErrNoTime", err)
	}
	for name, e := range map[string]audit.Event{
		"another clinic": ev(synthTenantB, AuditAdd, synthStart),
		"no action":      ev(synthTenant, "", synthStart),
		"zero time":      ev(synthTenant, AuditAdd, time.Time{}),
	} {
		if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart, e); !errors.Is(err, ErrBadEvent) {
			t.Errorf("Add with %s = %v; want ErrBadEvent", name, err)
		}
	}
	if n := pendingCount(t, s, synthTenant); n != 0 {
		t.Errorf("refused calls left %d pending events; want 0", n)
	}
}

func TestAddIsPendingUntilRelayed(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !m.Pending() {
		t.Fatalf("Add returned %+v; want pending", m)
	}
	if got := events(t, log); len(got) != 0 {
		t.Fatalf("chain holds %d events before the relay; want 0", len(got))
	}
	pending, err := store.PendingForTenant(ctx, synthTenant)
	if err != nil || len(pending) != 1 || pending[0].ID != m.ID {
		t.Fatalf("PendingForTenant = %+v, %v; want the new membership", pending, err)
	}
	relay(t, store, 1)
	list, err := store.ListActiveForClient(ctx, synthTenant, synthClient)
	if err != nil || len(list) != 1 || list[0].ActivatedAt == nil || list[0].Pending() {
		t.Fatalf("after relay ListActiveForClient = %+v, %v; want one active membership", list, err)
	}
	got := events(t, log)
	if len(got) != 1 {
		t.Fatalf("chain holds %d events after the relay; want 1", len(got))
	}
	e := got[0]
	if e.Action != AuditAdd || e.ObjectType != ObjectType || e.ObjectID != m.ID || e.Outcome != OutcomeAllowed ||
		e.ActorUserID != synthAdmin || e.Source != "SYNTH-test" {
		t.Errorf("add audited as %+v", e)
	}
	if !list[0].ActivatedAt.Equal(e.At) {
		t.Errorf("ActivatedAt = %v; want the event's At %v", list[0].ActivatedAt, e.At)
	}
	if pending, _ := store.PendingForTenant(ctx, synthTenant); len(pending) != 0 {
		t.Errorf("PendingForTenant after relay = %+v; want none", pending)
	}
}

func TestEndTakesEffectAtOnceAndItsRecordLands(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	relay(t, store, 1)
	if err := svc.End(ctx, admin(), m.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if list, _ := store.ListActiveForClient(ctx, synthTenant, synthClient); len(list) != 0 {
		t.Fatalf("ListActiveForClient after End = %+v; want none at once", list)
	}
	if got := events(t, log); len(got) != 1 {
		t.Fatalf("chain holds %d events before the end's relay; want 1", len(got))
	}
	pending, _ := store.PendingForTenant(ctx, synthTenant)
	if len(pending) != 1 || pending[0].ID != m.ID || pending[0].EndedAt == nil {
		t.Fatalf("PendingForTenant = %+v; want the ended membership", pending)
	}
	relay(t, store, 1)
	got := events(t, log)
	if len(got) != 2 || got[1].Action != AuditEnd || got[1].ObjectID != m.ID {
		t.Fatalf("chain after the end's relay = %+v; want add then end", got)
	}
	if pending, _ := store.PendingForTenant(ctx, synthTenant); len(pending) != 0 {
		t.Errorf("PendingForTenant after relay = %+v; want none", pending)
	}
}

func TestRefusedChangeSavesNothing(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := svc.Add(ctx, admin(), synthClinician, synthClient); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("double Add = %v; want ErrAlreadyActive", err)
	}
	if err := svc.End(ctx, admin(), newMemberID(t)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("End of an unknown id = %v; want ErrNotFound", err)
	}
	if n := pendingCount(t, store, synthTenant); n != 1 {
		t.Fatalf("pending events = %d; want only the first add's", n)
	}
	if list, _ := store.ListActiveForClient(ctx, synthTenant, synthClient); len(list) != 1 || list[0].ID != m.ID {
		t.Fatalf("ListActiveForClient = %+v; want only the first membership", list)
	}
	// The refusals went straight to the chain, outcome error.
	got := events(t, log)
	if len(got) != 2 || got[0].Action != AuditAdd || got[0].Outcome != OutcomeError ||
		got[1].Action != AuditEnd || got[1].Outcome != OutcomeError {
		t.Fatalf("chain = %+v; want add/error then end/error", got)
	}
	if err := svc.End(ctx, admin(), m.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if err := svc.End(ctx, admin(), m.ID); !errors.Is(err, ErrAlreadyEnded) {
		t.Fatalf("double End = %v; want ErrAlreadyEnded", err)
	}
	if n := pendingCount(t, store, synthTenant); n != 2 {
		t.Fatalf("pending events = %d; want the add's and the one end's", n)
	}
	relay(t, store, 2)
	events(t, log)
}

func TestRelayDeliversInIDOrderOnce(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	var want []string
	for _, client := range []string{synthClient, synthClient2, synthClient3} {
		m, err := svc.Add(ctx, admin(), synthClinician, client)
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		want = append(want, m.ID)
	}
	relay(t, store, 3)
	got := events(t, log)
	if len(got) != 3 {
		t.Fatalf("chain holds %d events; want 3", len(got))
	}
	for i := range want {
		if got[i].ObjectID != want[i] {
			t.Errorf("chain event %d is on %s; want %s (id order)", i, got[i].ObjectID, want[i])
		}
	}
	relay(t, store, 0)
	events(t, log)
}

func TestDeliverForAnotherTenantDoesNothing(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	if _, err := svc.Add(ctx, admin(), synthClinician, synthClient); err != nil {
		t.Fatalf("Add: %v", err)
	}
	p, _ := store.Pending(ctx, synthTenant, 0)
	n, err := store.Deliver(ctx, synthTenantB, []int64{p[0].ID})
	if err != nil || n != 0 {
		t.Fatalf("Deliver from another clinic = %d, %v; want 0", n, err)
	}
	if pendingCount(t, store, synthTenant) != 1 || len(events(t, log)) != 0 {
		t.Fatal("Deliver from another clinic moved the event")
	}
	if n, err := store.Deliver(ctx, synthTenant, nil); err != nil || n != 0 {
		t.Fatalf("Deliver of no ids = %d, %v; want 0", n, err)
	}
}

func TestServicePendingListsUndelivered(t *testing.T) {
	ctx := context.Background()
	svc, store, log := newService(t)
	a, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add a: %v", err)
	}
	relay(t, store, 1)
	b, err := svc.Add(ctx, admin(), synthClinic2, synthClient)
	if err != nil {
		t.Fatalf("Add b: %v", err)
	}
	if err := svc.End(ctx, admin(), a.ID); err != nil {
		t.Fatalf("End a: %v", err)
	}
	frontDesk := authz.Actor{TenantID: synthTenant, UserID: synthClinic2, Role: authz.RoleFrontDesk, MFAVerified: true}
	list, err := svc.Pending(ctx, frontDesk)
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(list) != 2 || list[0].ID != a.ID || list[1].ID != b.ID {
		t.Fatalf("Pending = %+v; want the ended a and the pending b", list)
	}
	got := events(t, log)
	last := got[len(got)-1]
	if last.Action != AuditView || last.ObjectID != PendingObjectID || last.Outcome != OutcomeAllowed || last.ActorUserID != synthClinic2 {
		t.Errorf("Pending audited as %+v", last)
	}
	relay(t, store, 2)
	if list, err := svc.Pending(ctx, admin()); err != nil || len(list) != 0 {
		t.Errorf("Pending after relay = %+v, %v; want none", list, err)
	}
	noMFA := authz.Actor{TenantID: synthTenant, UserID: synthClinic2, Role: authz.RoleFrontDesk}
	if list, err := svc.Pending(ctx, noMFA); !errors.Is(err, ErrForbidden) || list != nil {
		t.Errorf("Pending without MFA = %+v, %v; want ErrForbidden", list, err)
	}
	got = events(t, log)
	last = got[len(got)-1]
	if last.Action != AuditRefused || last.ObjectID != PendingObjectID || last.Outcome != OutcomeDenied {
		t.Errorf("refused Pending audited as %+v", last)
	}
}

func TestNonAdminRefusedAndAudited(t *testing.T) {
	ctx := context.Background()
	refused := map[string]authz.Actor{
		"clinician":  {TenantID: synthTenant, UserID: synthClinician, Role: authz.RoleClinician, MFAVerified: true},
		"front desk": {TenantID: synthTenant, UserID: synthClinician, Role: authz.RoleFrontDesk, MFAVerified: true},
		"no mfa":     {TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin},
		"disabled":   {TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true, Disabled: true},
		"no user":    {TenantID: synthTenant, Role: authz.RoleAdmin, MFAVerified: true},
	}
	for name, actor := range refused {
		svc, store, log := newService(t)
		m, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinic2, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart))
		if err != nil {
			t.Fatalf("%s: seed Add: %v", name, err)
		}
		if _, err := svc.Add(ctx, actor, synthClinician, synthClient); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: Add = %v; want ErrForbidden", name, err)
		}
		if err := svc.End(ctx, actor, m.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: End = %v; want ErrForbidden", name, err)
		}
		list, _ := store.ListActiveForClient(ctx, synthTenant, synthClient)
		if len(list) != 1 || list[0].ID != m.ID {
			t.Errorf("%s: a refused actor changed the care team: %+v", name, list)
		}
		if n := pendingCount(t, store, synthTenant); n != 1 {
			t.Errorf("%s: pending events = %d; want only the seed's", name, n)
		}
		got := events(t, log)
		if len(got) != 2 {
			t.Fatalf("%s: audit holds %d events; want 2 refusals", name, len(got))
		}
		for i, wantObj := range []string{synthClinician, m.ID} {
			if got[i].Action != AuditRefused || got[i].Outcome != OutcomeDenied || got[i].ObjectID != wantObj ||
				got[i].ObjectType != ObjectType {
				t.Errorf("%s: refusal %d audited as %+v", name, i, got[i])
			}
		}
	}
}

type failingAudit struct{}

func (failingAudit) Last(context.Context, string) (audit.Event, bool, error) {
	return audit.Event{}, false, errors.New("SYNTH audit down")
}
func (failingAudit) Append(context.Context, audit.Event) error { return errors.New("SYNTH audit down") }
func (failingAudit) All(context.Context, string) ([]audit.Event, error) {
	return nil, nil
}

func TestChangesDoNotWaitOnTheChain(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc, err := NewService(store, audit.NewWriter(failingAudit{}), "SYNTH-test")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	// The chain is unwritable, yet an allowed change is saved with its
	// pending record: the admin never has to retry.
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add with the chain down: %v", err)
	}
	if err := svc.End(ctx, admin(), m.ID); err != nil {
		t.Fatalf("End with the chain down: %v", err)
	}
	if n := pendingCount(t, store, synthTenant); n != 2 {
		t.Errorf("pending events = %d; want 2", n)
	}
	clinician := authz.Actor{TenantID: synthTenant, UserID: synthClinician, Role: authz.RoleClinician, MFAVerified: true}
	if _, err := svc.Add(ctx, clinician, synthClinician, synthClient); !errors.Is(err, ErrForbidden) || !errors.Is(err, ErrAudit) {
		t.Errorf("refused Add with audit down = %v; want ErrForbidden and ErrAudit", err)
	}
	if _, err := NewService(nil, audit.NewWriter(audit.NewMemoryStore()), ""); err == nil {
		t.Error("NewService without a store succeeded")
	}
}

func TestWhoMayViewACareTeam(t *testing.T) {
	ctx := context.Background()
	clinicianOn := authz.Actor{TenantID: synthTenant, UserID: synthClinician, Role: authz.RoleClinician, MFAVerified: true}
	clinicianOff := authz.Actor{TenantID: synthTenant, UserID: synthClinic2, Role: authz.RoleClinician, MFAVerified: true}
	frontDesk := authz.Actor{TenantID: synthTenant, UserID: synthClinic2, Role: authz.RoleFrontDesk, MFAVerified: true}
	cases := []struct {
		name  string
		actor authz.Actor
		allow bool
	}{
		{"admin", admin(), true},
		{"front desk", frontDesk, true},
		{"clinician on the team", clinicianOn, true},
		{"clinician not on the team", clinicianOff, false},
		{"front desk without mfa", authz.Actor{TenantID: synthTenant, UserID: synthClinic2, Role: authz.RoleFrontDesk}, false},
		{"disabled admin", authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true, Disabled: true}, false},
		{"unknown role", authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: "SYNTH-role", MFAVerified: true}, false},
	}
	for _, c := range cases {
		svc, store, log := newService(t)
		if _, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart)); err != nil {
			t.Fatalf("%s: seed Add: %v", c.name, err)
		}
		list, err := svc.ListActiveForClient(ctx, c.actor, synthClient)
		got := events(t, log)
		if len(got) != 1 {
			t.Fatalf("%s: audit holds %d events; want 1 for the view", c.name, len(got))
		}
		e := got[0]
		if e.ObjectType != ObjectType || e.ObjectID != synthClient || e.ActorUserID != c.actor.UserID {
			t.Errorf("%s: view audited as %+v", c.name, e)
		}
		if c.allow {
			if err != nil || len(list) != 1 {
				t.Errorf("%s: ListActiveForClient = %+v, %v; want the one membership", c.name, list, err)
			}
			if e.Action != AuditView || e.Outcome != OutcomeAllowed {
				t.Errorf("%s: audited %s/%s; want %s/%s", c.name, e.Action, e.Outcome, AuditView, OutcomeAllowed)
			}
		} else {
			if !errors.Is(err, ErrForbidden) || list != nil {
				t.Errorf("%s: ListActiveForClient = %+v, %v; want ErrForbidden and nothing", c.name, list, err)
			}
			if e.Action != AuditRefused || e.Outcome != OutcomeDenied {
				t.Errorf("%s: audited %s/%s; want %s/%s", c.name, e.Action, e.Outcome, AuditRefused, OutcomeDenied)
			}
		}
	}
}

func TestViewNotReturnedWhenItCannotBeAudited(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if _, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart, ev(synthTenant, AuditAdd, synthStart)); err != nil {
		t.Fatalf("seed Add: %v", err)
	}
	svc, err := NewService(store, audit.NewWriter(failingAudit{}), "SYNTH-test")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	list, err := svc.ListActiveForClient(ctx, admin(), synthClient)
	if !errors.Is(err, ErrAudit) || list != nil {
		t.Fatalf("ListActiveForClient with audit down = %+v, %v; want ErrAudit and nothing", list, err)
	}
	if list, err := svc.Pending(ctx, admin()); !errors.Is(err, ErrAudit) || list != nil {
		t.Fatalf("Pending with audit down = %+v, %v; want ErrAudit and nothing", list, err)
	}
}

// newMemberID returns a fresh synthetic membership id.
func newMemberID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}
