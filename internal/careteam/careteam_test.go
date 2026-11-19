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
)

var synthStart = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

func admin() authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
}

func newService(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	store, log := NewMemoryStore(), audit.NewMemoryStore()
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

func TestMemoryStoreAddEndList(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	m, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !m.Active() || m.ID == "" || !m.StartedAt.Equal(synthStart) {
		t.Fatalf("Add returned %+v", m)
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("second active Add = %v; want ErrAlreadyActive", err)
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinic2, synthClient, synthStart); err != nil {
		t.Fatalf("Add for a second clinician: %v", err)
	}
	if err := s.End(ctx, synthTenantB, m.ID, synthStart.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("End from another clinic = %v; want ErrNotFound", err)
	}
	if err := s.End(ctx, synthTenant, m.ID, synthStart.Add(-time.Hour)); !errors.Is(err, ErrEndBeforeStart) {
		t.Fatalf("End before start = %v; want ErrEndBeforeStart", err)
	}
	if err := s.End(ctx, synthTenant, m.ID, synthStart.Add(time.Hour)); err != nil {
		t.Fatalf("End: %v", err)
	}
	if err := s.End(ctx, synthTenant, m.ID, synthStart.Add(2*time.Hour)); !errors.Is(err, ErrAlreadyEnded) {
		t.Fatalf("End twice = %v; want ErrAlreadyEnded", err)
	}
	list, err := s.ListActiveForClient(ctx, synthTenant, synthClient)
	if err != nil {
		t.Fatalf("ListActiveForClient: %v", err)
	}
	if len(list) != 1 || list[0].ClinicianID != synthClinic2 {
		t.Fatalf("ListActiveForClient = %+v; want only the second clinician", list)
	}
	again, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("Add again after End: %v", err)
	}
	if again.ID == m.ID {
		t.Error("Add again after End reused the ended membership's id")
	}
}

func TestMemoryStoreRefusesBadIDs(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	for _, bad := range []string{"", "SYNTH-not-a-uuid", "5A5A5A5A-0000-4000-8000-000000000001"} {
		if _, err := s.Add(ctx, newMemberID(t), bad, synthClinician, synthClient, synthStart); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Add tenant %q = %v; want ErrInvalidID", bad, err)
		}
		if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, bad, synthStart); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Add client %q = %v; want ErrInvalidID", bad, err)
		}
		if err := s.End(ctx, synthTenant, bad, synthStart); !errors.Is(err, ErrInvalidID) {
			t.Errorf("End member %q = %v; want ErrInvalidID", bad, err)
		}
	}
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, time.Time{}); !errors.Is(err, ErrNoTime) {
		t.Errorf("Add with a zero time = %v; want ErrNoTime", err)
	}
}

func TestAdminAddsAndEndsAudited(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newService(t)
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := svc.End(ctx, admin(), m.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	ev := events(t, log)
	if len(ev) != 2 {
		t.Fatalf("audit holds %d events; want 2", len(ev))
	}
	for i, want := range []string{AuditAdd, AuditEnd} {
		e := ev[i]
		if e.Action != want || e.ObjectType != ObjectType || e.ObjectID != m.ID || e.Outcome != OutcomeAllowed ||
			e.ActorUserID != synthAdmin || e.Source != "SYNTH-test" {
			t.Errorf("audit event %d = %+v; want %s on the member id, allowed", i, e, want)
		}
	}
	list, err := svc.ListActiveForClient(ctx, admin(), synthClient)
	if err != nil || len(list) != 0 {
		t.Errorf("ListActiveForClient after End = %v, %v; want none", list, err)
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
		m, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinic2, synthClient, synthStart)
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
		ev := events(t, log)
		if len(ev) != 2 {
			t.Fatalf("%s: audit holds %d events; want 2 refusals", name, len(ev))
		}
		for i, wantObj := range []string{synthClinician, m.ID} {
			if ev[i].Action != AuditRefused || ev[i].Outcome != OutcomeDenied || ev[i].ObjectID != wantObj ||
				ev[i].ObjectType != ObjectType {
				t.Errorf("%s: refusal %d audited as %+v", name, i, ev[i])
			}
		}
	}
}

func TestDoubleAddAndDoubleEndRefusedAndAudited(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newService(t)
	m, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := svc.Add(ctx, admin(), synthClinician, synthClient); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("double Add = %v; want ErrAlreadyActive", err)
	}
	if err := svc.End(ctx, admin(), m.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if err := svc.End(ctx, admin(), m.ID); !errors.Is(err, ErrAlreadyEnded) {
		t.Fatalf("double End = %v; want ErrAlreadyEnded", err)
	}
	ev := events(t, log)
	want := []struct{ action, outcome string }{
		// Each change is recorded before it is made; a refused change gets a
		// second record, outcome error, on the same id.
		{AuditAdd, OutcomeAllowed}, {AuditAdd, OutcomeAllowed}, {AuditAdd, OutcomeError},
		{AuditEnd, OutcomeAllowed}, {AuditEnd, OutcomeAllowed}, {AuditEnd, OutcomeError},
	}
	if len(ev) != len(want) {
		t.Fatalf("audit holds %d events; want %d", len(ev), len(want))
	}
	for i, w := range want {
		if ev[i].Action != w.action || ev[i].Outcome != w.outcome {
			t.Errorf("audit event %d = %s/%s; want %s/%s", i, ev[i].Action, ev[i].Outcome, w.action, w.outcome)
		}
	}
}

func TestListActiveForClientSkipsEnded(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t)
	a, err := svc.Add(ctx, admin(), synthClinician, synthClient)
	if err != nil {
		t.Fatalf("Add a: %v", err)
	}
	b, err := svc.Add(ctx, admin(), synthClinic2, synthClient)
	if err != nil {
		t.Fatalf("Add b: %v", err)
	}
	if err := svc.End(ctx, admin(), a.ID); err != nil {
		t.Fatalf("End a: %v", err)
	}
	list, err := svc.ListActiveForClient(ctx, admin(), synthClient)
	if err != nil {
		t.Fatalf("ListActiveForClient: %v", err)
	}
	if len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("ListActiveForClient = %+v; want only b", list)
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

func TestAuditFailureIsReported(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	seeded, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinic2, synthClient, synthStart)
	if err != nil {
		t.Fatalf("seed Add: %v", err)
	}
	svc, err := NewService(store, audit.NewWriter(failingAudit{}), "SYNTH-test")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Add(ctx, admin(), synthClinician, synthClient); !errors.Is(err, ErrAudit) {
		t.Errorf("Add with audit down = %v; want ErrAudit", err)
	}
	if err := svc.End(ctx, admin(), seeded.ID); !errors.Is(err, ErrAudit) {
		t.Errorf("End with audit down = %v; want ErrAudit", err)
	}
	// Nothing changed: the add never happened and the end never happened.
	list, _ := store.ListActiveForClient(ctx, synthTenant, synthClient)
	if len(list) != 1 || list[0].ID != seeded.ID {
		t.Errorf("a change went through without its record: %+v", list)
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
		if _, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart); err != nil {
			t.Fatalf("%s: seed Add: %v", c.name, err)
		}
		list, err := svc.ListActiveForClient(ctx, c.actor, synthClient)
		ev := events(t, log)
		if len(ev) != 1 {
			t.Fatalf("%s: audit holds %d events; want 1 for the view", c.name, len(ev))
		}
		e := ev[0]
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
	if _, err := store.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, synthStart); err != nil {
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
