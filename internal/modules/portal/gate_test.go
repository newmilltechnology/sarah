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
		portal.OpMakeLink:      {true, true, false, false},
		portal.OpRevokeLink:    {true, true, false, false},
		portal.OpListBookings:  {true, true, false, false},
		portal.OpDecideBooking: {true, true, false, false},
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
	for _, op := range []portal.StaffOp{portal.OpMakeLink, portal.OpRevokeLink} {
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
		if got, _ := g.Allow(ctx, a, portal.OpListBookings, ""); got {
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

// The role gate decides who may revoke a link: the front desk may, a
// clinician may not.
func TestServiceWithRoleGate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	member := portalfixtures.NewID()
	fc := fakeClients{visible: map[string]bool{e.client: true}, team: map[string]bool{e.client: true}, member: member}
	g := portal.RoleGate{Clients: fc}
	purposes := portal.NewPurposes()
	if err := purposes.Register(portalfixtures.SynthPurposeDef(func(ctx context.Context, a authz.Actor, subjectID, _ string) error {
		if ok, err := g.Allow(ctx, a, portal.OpRevokeLink, subjectID); err != nil || !ok {
			return portal.ErrForbidden
		}
		return nil
	}, nil)); err != nil {
		t.Fatal(err)
	}
	svc, err := portal.NewService(portal.Config{Store: e.store, BirthDates: portalfixtures.BirthDates{e.client: e.birth},
		Gate: g, Writer: e.writer(), Clock: e.clock.Now, Settings: e.set, Purposes: purposes})
	if err != nil {
		t.Fatal(err)
	}
	_, l := e.link()
	desk := authz.Actor{TenantID: e.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleFrontDesk, MFAVerified: true}
	clin := authz.Actor{TenantID: e.tenant, UserID: member, Role: authz.RoleClinician, MFAVerified: true}
	if err := svc.RevokeLink(ctx, clin, l.ID); err != portal.ErrForbidden {
		t.Fatalf("clinician revoke: %v", err)
	}
	if err := svc.RevokeLink(ctx, desk, l.ID); err != nil {
		t.Fatalf("front desk revoke: %v", err)
	}
}
