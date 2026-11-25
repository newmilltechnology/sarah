package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/switches"
)

const (
	synthTenant    = "4b4b4b4b-0000-4000-8000-000000000001"
	synthClinician = "4b4b4b4b-0000-4000-8000-0000000000c1"
	synthOffTeam   = "4b4b4b4b-0000-4000-8000-0000000000c2"
	synthAdmin     = "4b4b4b4b-0000-4000-8000-0000000000a1"
	synthDesk      = "4b4b4b4b-0000-4000-8000-0000000000f1"
	synthClient    = "4b4b4b4b-0000-4000-8000-0000000000d1"
)

var synthDay = time.Date(2026, 11, 19, 15, 30, 0, 0, time.UTC)

type team struct{}

func (team) OnCareTeam(tenantID, clinicianID, clientRef string) bool {
	return tenantID == synthTenant && clinicianID == synthClinician && clientRef == synthClient
}

type policies struct{ fail bool }

func (p policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	if p.fail {
		return authz.Policy{}, errors.New("SYNTH policy down")
	}
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

func newSvc(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	store, log := NewMemoryStore(), audit.NewMemoryStore()
	svc, err := NewService(store, policies{}, audit.NewWriter(log), func() time.Time { return synthDay })
	if err != nil {
		t.Fatal(err)
	}
	svc.WithCustomers(knownCustomers{})
	return svc, store, log
}

func chain(t *testing.T, log *audit.MemoryStore) []audit.Event {
	t.Helper()
	all, _ := log.All(context.Background(), synthTenant)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	return all
}

func TestClinicianOnTeamWritesAndReads(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newSvc(t)
	clin := actor(synthClinician, authz.RoleClinician)
	n, err := svc.Write(ctx, clin, synthClient, KindSession, "", synthDay, "  SYNTH session note text  ")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n.Body != "SYNTH session note text" || n.AuthorUserID != synthClinician || !n.Synthetic {
		t.Fatalf("Write returned %v", n)
	}
	add, err := svc.Write(ctx, clin, synthClient, KindAddendum, n.ID, synthDay, "SYNTH addendum")
	if err != nil || add.AmendsNoteID != n.ID {
		t.Fatalf("addendum = %v, %v", add, err)
	}
	list, err := svc.List(ctx, clin, synthClient)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %v, %v; want both notes", list, err)
	}
	if list, err := svc.List(ctx, actor(synthAdmin, authz.RoleAdmin), synthClient); err != nil || len(list) != 2 {
		t.Fatalf("admin List = %v, %v; want read allowed", list, err)
	}
	events := chain(t, log)
	want := []string{AuditWrite + "/" + OutcomeAllowed, AuditWrite + "/" + OutcomeAllowed, AuditRead + "/" + OutcomeAllowed, AuditRead + "/" + OutcomeAllowed}
	if len(events) != len(want) {
		t.Fatalf("chain holds %d events; want %d", len(events), len(want))
	}
	for i, e := range events {
		if e.Action+"/"+e.Outcome != want[i] {
			t.Errorf("event %d = %s/%s; want %s", i, e.Action, e.Outcome, want[i])
		}
		if strings.Contains(fmt.Sprint(e), "SYNTH session") {
			t.Error("note text reached the audit chain")
		}
	}
	if events[0].ObjectID != n.ID || events[2].ObjectID != synthClient {
		t.Errorf("audit objects = %s, %s", events[0].ObjectID, events[2].ObjectID)
	}
}

func TestRefusedActorsAreAudited(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		a         authz.Actor
		mayRead   bool
		mayWrite  bool
		readCount int
	}{
		"clinician off the team": {actor(synthOffTeam, authz.RoleClinician), false, false, 0},
		"front desk":             {actor(synthDesk, authz.RoleFrontDesk), false, false, 0},
		"admin":                  {actor(synthAdmin, authz.RoleAdmin), true, false, 0},
		"no mfa":                 {authz.Actor{TenantID: synthTenant, UserID: synthClinician, Role: authz.RoleClinician}, false, false, 0},
	}
	for name, c := range cases {
		svc, store, log := newSvc(t)
		_, err := svc.Write(ctx, c.a, synthClient, KindSession, "", synthDay, "SYNTH")
		if c.mayWrite != (err == nil) || (err != nil && !errors.Is(err, ErrForbidden)) {
			t.Errorf("%s: Write = %v", name, err)
		}
		_, err = svc.List(ctx, c.a, synthClient)
		if c.mayRead != (err == nil) {
			t.Errorf("%s: List = %v", name, err)
		}
		if list, _ := store.ListForClient(ctx, synthTenant, synthClient); len(list) != 0 {
			t.Errorf("%s: a refused write saved a note", name)
		}
		events := chain(t, log)
		if len(events) != 2 || events[0].Outcome != OutcomeDenied {
			t.Errorf("%s: chain = %v; want the refused write and the read", name, events)
		}
	}
}

func TestBadNotesRefused(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newSvc(t)
	clin := actor(synthClinician, authz.RoleClinician)
	for name, f := range map[string]func() error{
		"empty body": func() error {
			_, err := svc.Write(ctx, clin, synthClient, KindSession, "", synthDay, "   ")
			return err
		},
		"long body": func() error {
			_, err := svc.Write(ctx, clin, synthClient, KindSession, "", synthDay, strings.Repeat("x", MaxBodyRunes+1))
			return err
		},
		"bad kind": func() error { _, err := svc.Write(ctx, clin, synthClient, "SYNTH", "", synthDay, "x"); return err },
		"no date": func() error {
			_, err := svc.Write(ctx, clin, synthClient, KindSession, "", time.Time{}, "x")
			return err
		},
		"orphan addendum": func() error {
			_, err := svc.Write(ctx, clin, synthClient, KindAddendum, synthAdmin, synthDay, "x")
			return err
		},
		"addendum with no target": func() error {
			_, err := svc.Write(ctx, clin, synthClient, KindAddendum, "", synthDay, "x")
			return err
		},
	} {
		if err := f(); !errors.Is(err, ErrBadNote) {
			t.Errorf("%s = %v; want ErrBadNote", name, err)
		}
	}
	if _, err := svc.Write(ctx, clin, "SYNTH-not-a-uuid", KindSession, "", synthDay, "x"); !errors.Is(err, ErrForbidden) {
		t.Errorf("bad client id = %v; want ErrForbidden", err)
	}
}

type failingAudit struct{}

func (failingAudit) Last(context.Context, string) (audit.Event, bool, error) {
	return audit.Event{}, false, errors.New("SYNTH audit down")
}
func (failingAudit) Append(context.Context, audit.Event) error          { return errors.New("SYNTH audit down") }
func (failingAudit) All(context.Context, string) ([]audit.Event, error) { return nil, nil }

func TestNothingSavedOrShownWithoutItsRecord(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc, _ := NewService(store, policies{}, audit.NewWriter(failingAudit{}), func() time.Time { return synthDay })
	svc.WithCustomers(knownCustomers{})
	clin := actor(synthClinician, authz.RoleClinician)
	if _, err := svc.Write(ctx, clin, synthClient, KindSession, "", synthDay, "SYNTH"); !errors.Is(err, ErrInternal) {
		t.Fatalf("Write with audit down = %v; want ErrInternal", err)
	}
	if list, _ := store.ListForClient(ctx, synthTenant, synthClient); len(list) != 0 {
		t.Fatal("a note was saved without its record")
	}
	if list, err := svc.List(ctx, clin, synthClient); !errors.Is(err, ErrInternal) || list != nil {
		t.Fatalf("List with audit down = %v, %v", list, err)
	}
	svc2, _ := NewService(store, policies{fail: true}, audit.NewWriter(audit.NewMemoryStore()), nil)
	if _, err := svc2.List(ctx, clin, synthClient); !errors.Is(err, ErrInternal) {
		t.Fatalf("List with policy down = %v", err)
	}
	if _, err := NewService(nil, policies{}, nil, nil); err == nil {
		t.Fatal("NewService with nothing succeeded")
	}
}

func TestNotePrintsIDsOnly(t *testing.T) {
	n := Note{ID: synthClient, TenantID: synthTenant, ClientID: synthClient, Body: "SYNTH secret text"}
	for _, s := range []string{n.String(), fmt.Sprintf("%#v", n), fmt.Sprintf("%v", n), n.LogValue().String()} {
		if strings.Contains(s, "SYNTH secret") {
			t.Errorf("note printed its body: %s", s)
		}
	}
}
