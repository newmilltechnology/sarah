package portal_test

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
)

// fakeClients sees the clients in visible and puts the clinician in team on
// the care team of every client in it.
type fakeClients struct {
	visible map[string]bool
	team    map[string]bool
	member  string
	err     error
}

func (f fakeClients) ClientVisible(_ context.Context, _ authz.Actor, clientID string) (bool, error) {
	return f.visible[clientID], f.err
}

func (f fakeClients) OnCareTeam(_ context.Context, a authz.Actor, clientID string) (bool, error) {
	return a.UserID == f.member && f.team[clientID], f.err
}

func TestRoleGateMatrix(t *testing.T) {
	ctx := context.Background()
	tenant, client, other := portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID()
	member := portalfixtures.NewID()
	fc := fakeClients{visible: map[string]bool{client: true}, team: map[string]bool{client: true}, member: member}
	g := portal.RoleGate{Clients: fc}
	actor := func(role authz.Role, user string) authz.Actor {
		return authz.Actor{TenantID: tenant, UserID: user, Role: role, MFAVerified: true}
	}
	admin := actor(authz.RoleAdmin, portalfixtures.NewID())
	desk := actor(authz.RoleFrontDesk, portalfixtures.NewID())
	onTeam := actor(authz.RoleClinician, member)
	offTeam := actor(authz.RoleClinician, portalfixtures.NewID())
	unknown := actor(authz.Role("SYNTH-role"), portalfixtures.NewID())

	type want struct {
		admin, desk, onTeam, offTeam bool
	}
	cases := map[portal.StaffOp]want{
		portal.OpMakeLink:        {true, true, false, false},
		portal.OpRevokeLink:      {true, true, false, false},
		portal.OpListSubmissions: {true, true, true, false},
		portal.OpReadSubmission:  {true, false, true, false},
		portal.OpListForms:       {true, true, true, true},
		portal.OpAddForm:         {true, false, false, false},
		portal.OpListBookings:    {true, true, false, false},
		portal.OpDecideBooking:   {true, true, false, false},
	}
	for op, w := range cases {
		for name, c := range map[string]struct {
			a    authz.Actor
			want bool
		}{"admin": {admin, w.admin}, "front desk": {desk, w.desk}, "clinician on team": {onTeam, w.onTeam}, "clinician off team": {offTeam, w.offTeam}} {
			got, err := g.Allow(ctx, c.a, op, client)
			if err != nil || got != c.want {
				t.Errorf("%s %s: %v %v", op, name, got, err)
			}
		}
		if got, _ := g.Allow(ctx, unknown, op, client); got {
			t.Errorf("%s: unknown role allowed", op)
		}
	}
	// A client the actor cannot see.
	for _, op := range []portal.StaffOp{portal.OpMakeLink, portal.OpReadSubmission, portal.OpListSubmissions} {
		if got, _ := g.Allow(ctx, admin, op, other); got {
			t.Errorf("%s on an unseen client allowed", op)
		}
		if got, _ := g.Allow(ctx, admin, op, "SYNTH-not-a-uuid"); got {
			t.Errorf("%s on a bad client id allowed", op)
		}
	}
	// Unknown op, disabled, no MFA, no ids, no client source.
	if got, _ := g.Allow(ctx, admin, portal.StaffOp("SYNTH-op"), client); got {
		t.Error("unknown op allowed")
	}
	for name, a := range map[string]authz.Actor{
		"disabled": {TenantID: tenant, UserID: admin.UserID, Role: authz.RoleAdmin, MFAVerified: true, Disabled: true},
		"no mfa":   {TenantID: tenant, UserID: admin.UserID, Role: authz.RoleAdmin},
		"no user":  {TenantID: tenant, Role: authz.RoleAdmin, MFAVerified: true},
	} {
		if got, _ := g.Allow(ctx, a, portal.OpListForms, ""); got {
			t.Errorf("%s allowed", name)
		}
	}
	if got, _ := (portal.RoleGate{}).Allow(ctx, admin, portal.OpMakeLink, client); got {
		t.Error("no client source allowed a client op")
	}
	failing := portal.RoleGate{Clients: fakeClients{err: errors.New("SYNTH down")}}
	if got, err := failing.Allow(ctx, admin, portal.OpMakeLink, client); got || err == nil {
		t.Error("a failing client source allowed or hid its error")
	}
}

func TestServiceWithRoleGate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	member := portalfixtures.NewID()
	fc := fakeClients{visible: map[string]bool{e.client: true}, team: map[string]bool{e.client: true}, member: member}
	svc, err := portal.NewService(portal.Config{Store: e.store, BirthDates: portalfixtures.BirthDates{e.client: e.birth},
		Gate: portal.RoleGate{Clients: fc}, Writer: e.writer(), Clock: e.clock.Now, Settings: e.set})
	if err != nil {
		t.Fatal(err)
	}
	desk := authz.Actor{TenantID: e.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleFrontDesk, MFAVerified: true}
	clin := authz.Actor{TenantID: e.tenant, UserID: member, Role: authz.RoleClinician, MFAVerified: true}
	tok, _, err := svc.MakeLink(ctx, desk, e.client, e.form.ID, 0)
	if err != nil {
		t.Fatalf("front desk make link: %v", err)
	}
	if _, _, err := svc.MakeLink(ctx, clin, e.client, e.form.ID, 0); err != portal.ErrForbidden {
		t.Fatalf("clinician make link: %v", err)
	}
	sub, err := svc.Submit(ctx, e.tenant, tok, e.birth, portalfixtures.SampleAnswers())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Submission(ctx, desk, sub.ID); err != portal.ErrForbidden {
		t.Fatalf("front desk read answers: %v", err)
	}
	if list, err := svc.SubmissionStatuses(ctx, desk, e.client); err != nil || len(list) != 1 {
		t.Fatalf("front desk status: %v", err)
	}
	if got, err := svc.Submission(ctx, clin, sub.ID); err != nil || got.Answers["preferred_name"] == "" {
		t.Fatalf("clinician on team read: %v", err)
	}
	if _, err := svc.AddForm(ctx, desk, portalfixtures.SampleForm(e.tenant, e.clock.Now())); err != portal.ErrForbidden {
		t.Fatalf("front desk add form: %v", err)
	}
	admin := authz.Actor{TenantID: e.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	f := portalfixtures.SampleForm(e.tenant, e.clock.Now())
	f.Version = 2
	added, err := svc.AddForm(ctx, admin, f)
	if err != nil || !added.Synthetic || added.TenantID != e.tenant {
		t.Fatalf("admin add form: %v", err)
	}
	if _, err := svc.AddForm(ctx, admin, f); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("repeat version: %v", err)
	}
	forms, err := svc.Forms(ctx, clin)
	if err != nil || len(forms) != 2 || forms[1].Version != 2 {
		t.Fatalf("forms: %v %d", err, len(forms))
	}
}

func TestEnsureFormIsIdempotent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	svc, err := portal.NewService(portal.Config{Store: e.store, BirthDates: portalfixtures.BirthDates{},
		Gate: portal.RoleGate{}, Writer: e.writer(), Clock: e.clock.Now, Settings: e.set})
	if err != nil {
		t.Fatal(err)
	}
	admin := authz.Actor{TenantID: e.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	// newEnv already put the sample form in the clinic: nothing is added.
	got, err := svc.EnsureForm(ctx, admin, portalfixtures.SampleForm(e.tenant, e.clock.Now()))
	if err != nil || got.ID != e.form.ID {
		t.Fatalf("existing form not returned: %v", err)
	}
	other := portalfixtures.NewID()
	oa := authz.Actor{TenantID: other, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	first, err := svc.EnsureForm(ctx, oa, portalfixtures.SampleForm(other, e.clock.Now()))
	if err != nil || !first.Synthetic || first.Name != portalfixtures.SampleFormName {
		t.Fatalf("first: %v", err)
	}
	again, err := svc.EnsureForm(ctx, oa, portalfixtures.SampleForm(other, e.clock.Now()))
	if err != nil || again.ID != first.ID {
		t.Fatal("second run added another form")
	}
	if forms, _ := svc.Forms(ctx, oa); len(forms) != 1 {
		t.Fatalf("%d forms", len(forms))
	}
	desk := authz.Actor{TenantID: other, UserID: portalfixtures.NewID(), Role: authz.RoleFrontDesk, MFAVerified: true}
	f := portalfixtures.SampleForm(other, e.clock.Now())
	f.Version = 9
	if _, err := svc.EnsureForm(ctx, desk, f); err != portal.ErrForbidden {
		t.Fatalf("front desk: %v", err)
	}
}
