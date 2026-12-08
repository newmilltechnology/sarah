package authz

import (
	"testing"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// fakeCareTeam is a small map-backed CareTeam for tests. Membership is keyed
// by teamKey.
type fakeCareTeam map[string]bool

// teamKey builds the map key: "tenant|user|client".
func teamKey(tenantID, userID, clientRef string) string {
	return tenantID + "|" + userID + "|" + clientRef
}

// OnCareTeam reports membership from the map.
func (f fakeCareTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return f[teamKey(tenantID, clinicianUserID, clientRef)]
}

// tenant builds a tenant with just the switches the rules read.
func tenant(auditReads, minNecessary, mfa switches.Level) switches.Tenant {
	return switches.Tenant{
		ID: "t1",
		Switches: switches.Set{
			AuditReads:   auditReads,
			MinNecessary: minNecessary,
			MFA:          mfa,
		},
	}
}

var (
	// testTeam puts the SYNTH clinician on one client's team only.
	testTeam = fakeCareTeam{
		teamKey("t1", "SYNTH_clinician", "SYNTH_client_a"): true,
	}
	testTenant = tenant(switches.Full, switches.Full, switches.Full)
	testPolicy = Policy{Tenant: testTenant, CareTeam: testTeam}

	admin     = Actor{TenantID: "t1", UserID: "SYNTH_admin", Role: RoleAdmin, MFAVerified: true}
	clinician = Actor{TenantID: "t1", UserID: "SYNTH_clinician", Role: RoleClinician, MFAVerified: true}
	frontDesk = Actor{TenantID: "t1", UserID: "SYNTH_front", Role: RoleFrontDesk, MFAVerified: true}
)

// rec builds a record in t1 about clientRef, written by author.
func rec(clientRef, author string) Object {
	return Object{
		TenantID:     "t1",
		Type:         "SYNTH_note",
		ID:           "SYNTH-0001",
		ClientRef:    clientRef,
		AuthorUserID: author,
	}
}

// allow builds an allowed Decision; audit_reads is Full so reads are audited
// unless the case says otherwise.
func allow(audit bool) Decision {
	return Decision{Allowed: true, Reason: ReasonAllowed, AuditAction: AuditAllow, Audit: audit}
}

// deny builds a denied Decision, which is always audited.
func deny(r Reason) Decision {
	return Decision{Allowed: false, Reason: r, AuditAction: AuditDeny, Audit: true}
}

func TestPolicyDecide(t *testing.T) {
	tests := []struct {
		name   string
		policy Policy
		actor  Actor
		act    Action
		obj    Object
		class  phiguard.Class
		want   Decision
	}{
		// a. Tenants must all be set and equal.
		{
			name:   "a allow: matching tenants",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "a deny: object in another tenant",
			policy: testPolicy, actor: admin, act: ActionRead,
			obj: Object{TenantID: "t2", Type: "SYNTH_note", ID: "SYNTH-0001"}, class: phiguard.P0,
			want: deny(ReasonCrossTenant),
		},
		{
			name:   "a deny: actor in another tenant",
			policy: testPolicy, actor: Actor{TenantID: "t2", UserID: "SYNTH_admin", Role: RoleAdmin, MFAVerified: true},
			act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonCrossTenant),
		},
		{
			name:   "a deny: empty policy tenant",
			policy: Policy{CareTeam: testTeam}, actor: admin, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonCrossTenant),
		},
		{
			name:   "a deny: empty object tenant",
			policy: testPolicy, actor: admin, act: ActionRead,
			obj: Object{Type: "SYNTH_note", ID: "SYNTH-0001"}, class: phiguard.P0,
			want: deny(ReasonCrossTenant),
		},
		// b. Disabled and anonymous actors.
		{
			name:   "b deny: disabled actor",
			policy: testPolicy, actor: Actor{TenantID: "t1", UserID: "SYNTH_clinician", Role: RoleClinician, Disabled: true, MFAVerified: true},
			act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonDisabled),
		},
		{
			name:   "b deny: empty UserID",
			policy: testPolicy, actor: Actor{TenantID: "t1", Role: RoleAdmin, MFAVerified: true},
			act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonNoActor),
		},
		// c. Unknown role, action and class.
		{
			name:   "c deny: unknown role",
			policy: testPolicy, actor: Actor{TenantID: "t1", UserID: "SYNTH_intern", Role: "intern", MFAVerified: true},
			act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonUnknownRole),
		},
		{
			name:   "c deny: unknown action",
			policy: testPolicy, actor: admin, act: "delete", obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonUnknownAction),
		},
		{
			name:   "c deny: unknown class",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("", ""), class: phiguard.Class(9),
			want: deny(ReasonUnknownClass),
		},
		// d. mfa switch.
		{
			name:   "d deny: mfa Full with MFAVerified false denies even P0",
			policy: testPolicy, actor: Actor{TenantID: "t1", UserID: "SYNTH_admin", Role: RoleAdmin, MFAVerified: false},
			act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonMFARequired),
		},
		{
			name:   "d allow: mfa Lower allows unverified MFA",
			policy: Policy{Tenant: tenant(switches.Full, switches.Full, switches.Lower), CareTeam: testTeam},
			actor:  Actor{TenantID: "t1", UserID: "SYNTH_admin", Role: RoleAdmin, MFAVerified: false},
			act:    ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		// f. P0.
		{
			name:   "f allow: P0 read for admin",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "f allow: P0 read for clinician",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "f allow: P0 read for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "f allow: P0 write for admin",
			policy: testPolicy, actor: admin, act: ActionWrite, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "f deny: P0 write for clinician",
			policy: testPolicy, actor: clinician, act: ActionWrite, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonDenied),
		},
		{
			name:   "f deny: P0 write for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionWrite, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonDenied),
		},
		// g. P1.
		{
			name:   "g allow: P1 read for admin",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g allow: P1 write for admin",
			policy: testPolicy, actor: admin, act: ActionWrite, obj: rec("", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g allow: P1 read for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionRead, obj: rec("", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g allow: P1 write for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionWrite, obj: rec("", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g allow: P1 read for clinician on the care team",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g allow: P1 write for clinician on the care team",
			policy: testPolicy, actor: clinician, act: ActionWrite, obj: rec("SYNTH_client_a", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g deny: P1 read for clinician off the team at min_necessary Full",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_b", ""), class: phiguard.P1,
			want: deny(ReasonDenied),
		},
		{
			name:   "g allow: P1 read for clinician off the team at min_necessary Lower",
			policy: Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionRead, obj: rec("SYNTH_client_b", ""), class: phiguard.P1,
			want: allow(true),
		},
		{
			name:   "g deny: P1 write for clinician off the team at min_necessary Lower",
			policy: Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionWrite, obj: rec("SYNTH_client_b", ""), class: phiguard.P1,
			want: deny(ReasonDenied),
		},
		// h. P2.
		{
			name:   "h deny: P2 read for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "h allow: P2 read for admin",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: allow(true),
		},
		{
			name:   "h deny: P2 write for admin",
			policy: testPolicy, actor: admin, act: ActionWrite, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "h allow: P2 read for clinician on the care team",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: allow(true),
		},
		{
			name:   "h allow: P2 write for clinician on the care team",
			policy: testPolicy, actor: clinician, act: ActionWrite, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: allow(true),
		},
		{
			name:   "h deny: P2 read for clinician off the team at min_necessary Full",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_b", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "h allow: P2 read for clinician off the team at min_necessary Lower",
			policy: Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionRead, obj: rec("SYNTH_client_b", ""), class: phiguard.P2,
			want: allow(true),
		},
		{
			name:   "h deny: P2 write for clinician off the team at min_necessary Lower",
			policy: Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionWrite, obj: rec("SYNTH_client_b", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "e deny: empty ClientRef means off the care team",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		// i. P3.
		{
			name:   "i allow: P3 read for clinician on the team who is the author",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", "SYNTH_clinician"), class: phiguard.P3,
			want: allow(true),
		},
		{
			name:   "i allow: P3 read for clinician on the team creating",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P3,
			want: allow(true),
		},
		{
			name:   "i deny: P3 read for clinician on the team who is not the author",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", "SYNTH_other"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		{
			name:   "i allow: P3 write for clinician on the team creating",
			policy: testPolicy, actor: clinician, act: ActionWrite, obj: rec("SYNTH_client_a", ""), class: phiguard.P3,
			want: allow(true),
		},
		{
			name:   "i deny: P3 for clinician off the team",
			policy: testPolicy, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_b", "SYNTH_clinician"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		{
			name:   "i deny: P3 for clinician off the team at min_necessary Lower",
			policy: Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionRead, obj: rec("SYNTH_client_b", "SYNTH_clinician"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		{
			name:   "i deny: P3 for admin",
			policy: testPolicy, actor: admin, act: ActionRead, obj: rec("SYNTH_client_a", "SYNTH_admin"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		{
			name:   "i deny: P3 for front_desk",
			policy: testPolicy, actor: frontDesk, act: ActionRead, obj: rec("SYNTH_client_a", "SYNTH_front"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		// audit_reads.
		{
			name:   "audit_reads Lower turns Audit off for an allowed read",
			policy: Policy{Tenant: tenant(switches.Lower, switches.Full, switches.Full), CareTeam: testTeam},
			actor:  admin, act: ActionRead, obj: rec("", ""), class: phiguard.P0,
			want: allow(false),
		},
		{
			name:   "audit_reads Lower keeps Audit on for an allowed write",
			policy: Policy{Tenant: tenant(switches.Lower, switches.Full, switches.Full), CareTeam: testTeam},
			actor:  admin, act: ActionWrite, obj: rec("", ""), class: phiguard.P0,
			want: allow(true),
		},
		{
			name:   "audit_reads Lower keeps Audit on for a denial",
			policy: Policy{Tenant: tenant(switches.Lower, switches.Full, switches.Full), CareTeam: testTeam},
			actor:  clinician, act: ActionWrite, obj: rec("", ""), class: phiguard.P0,
			want: deny(ReasonDenied),
		},
		// nil CareTeam.
		{
			name:   "nil CareTeam denies clinician P2 read",
			policy: Policy{Tenant: testTenant}, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", ""), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "nil CareTeam denies clinician P2 write",
			policy: Policy{Tenant: testTenant}, actor: clinician, act: ActionWrite, obj: rec("SYNTH_client_a", "SYNTH_clinician"), class: phiguard.P2,
			want: deny(ReasonDenied),
		},
		{
			name:   "nil CareTeam denies clinician P3 read",
			policy: Policy{Tenant: testTenant}, actor: clinician, act: ActionRead, obj: rec("SYNTH_client_a", "SYNTH_clinician"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
		{
			name:   "nil CareTeam denies clinician P3 write",
			policy: Policy{Tenant: testTenant}, actor: clinician, act: ActionWrite, obj: rec("SYNTH_client_a", "SYNTH_clinician"), class: phiguard.P3,
			want: deny(ReasonDenied),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.policy.Decide(tt.actor, tt.act, tt.obj, tt.class)
			if got != tt.want {
				t.Errorf("Decide() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFrontDeskP2ReadDeniedAdminAllowed(t *testing.T) {
	o := rec("SYNTH_client_a", "")
	front := testPolicy.Decide(frontDesk, ActionRead, o, phiguard.P2)
	if front.Allowed {
		t.Errorf("front_desk P2 read allowed, want denied: %+v", front)
	}
	if front.Reason != ReasonDenied || front.AuditAction != AuditDeny || !front.Audit {
		t.Errorf("front_desk P2 read Decision = %+v, want denied, authz.deny, audited", front)
	}
	adm := testPolicy.Decide(admin, ActionRead, o, phiguard.P2)
	if !adm.Allowed || adm.Reason != ReasonAllowed || adm.AuditAction != AuditAllow || !adm.Audit {
		t.Errorf("admin P2 read Decision = %+v, want allowed, authz.allow, audited", adm)
	}
}

func TestNilCareTeamDeniesClinicianP2AndP3(t *testing.T) {
	p := Policy{Tenant: testTenant}
	for _, tc := range []struct {
		act   Action
		class phiguard.Class
	}{
		{ActionRead, phiguard.P2},
		{ActionWrite, phiguard.P2},
		{ActionRead, phiguard.P3},
		{ActionWrite, phiguard.P3},
	} {
		got := p.Decide(clinician, tc.act, rec("SYNTH_client_a", clinician.UserID), tc.class)
		if got.Allowed {
			t.Errorf("nil CareTeam: clinician %s on P%d allowed, want denied: %+v", tc.act, int(tc.class), got)
		}
	}
}

func TestMinNecessaryLowerNeverLoosensWritesOrP3(t *testing.T) {
	p := Policy{Tenant: tenant(switches.Full, switches.Lower, switches.Full), CareTeam: testTeam}
	offTeam := rec("SYNTH_client_b", "")
	if got := p.Decide(clinician, ActionRead, offTeam, phiguard.P2); !got.Allowed {
		t.Errorf("min_necessary Lower: clinician P2 read off the team denied, want allowed: %+v", got)
	}
	if got := p.Decide(clinician, ActionWrite, offTeam, phiguard.P2); got.Allowed {
		t.Errorf("min_necessary Lower: clinician P2 write off the team allowed, want denied: %+v", got)
	}
	for _, act := range []Action{ActionRead, ActionWrite} {
		got := p.Decide(clinician, act, offTeam, phiguard.P3)
		if got.Allowed {
			t.Errorf("min_necessary Lower: clinician P3 %s off the team allowed, want denied: %+v", act, got)
		}
	}
	onTeam := p.Decide(clinician, ActionRead, rec("SYNTH_client_a", "SYNTH_other"), phiguard.P3)
	if onTeam.Allowed {
		t.Errorf("min_necessary Lower: clinician P3 read of another author's note allowed, want denied: %+v", onTeam)
	}
}

func TestAuditReadsLowerAffectsAllowedReadsOnly(t *testing.T) {
	p := Policy{Tenant: tenant(switches.Lower, switches.Full, switches.Full), CareTeam: testTeam}
	read := p.Decide(admin, ActionRead, rec("", ""), phiguard.P0)
	if !read.Allowed || read.Audit || read.AuditAction != AuditAllow {
		t.Errorf("audit_reads Lower: allowed read = %+v, want allowed, not audited, %s", read, AuditAllow)
	}
	write := p.Decide(admin, ActionWrite, rec("", ""), phiguard.P0)
	if !write.Allowed || !write.Audit || write.AuditAction != AuditAllow {
		t.Errorf("audit_reads Lower: allowed write = %+v, want allowed, audited, %s", write, AuditAllow)
	}
	refused := p.Decide(clinician, ActionWrite, rec("", ""), phiguard.P0)
	if refused.Allowed || !refused.Audit || refused.AuditAction != AuditDeny {
		t.Errorf("audit_reads Lower: denial = %+v, want denied, audited, %s", refused, AuditDeny)
	}
	full := Policy{Tenant: testTenant, CareTeam: testTeam}
	fullRead := full.Decide(admin, ActionRead, rec("", ""), phiguard.P0)
	if !fullRead.Audit {
		t.Errorf("audit_reads Full: allowed read = %+v, want audited", fullRead)
	}
}

func TestMFAFullRequiresVerificationEvenForP0(t *testing.T) {
	a := admin
	a.MFAVerified = false
	got := testPolicy.Decide(a, ActionRead, rec("", ""), phiguard.P0)
	if got.Allowed || got.Reason != ReasonMFARequired {
		t.Errorf("mfa Full with MFAVerified false = %+v, want denied %s", got, ReasonMFARequired)
	}
	verified := testPolicy.Decide(admin, ActionRead, rec("", ""), phiguard.P0)
	if !verified.Allowed {
		t.Errorf("mfa Full with MFAVerified true = %+v, want allowed", verified)
	}
}

// The property roles are known but get no core object, at any class, for
// any action, whatever the switches or care team say.
func TestPropertyRolesDeniedEverything(t *testing.T) {
	for _, role := range []Role{RoleMaintenanceTech, RoleVendor} {
		if !PropertyRole(role) || !KnownRole(role) {
			t.Fatalf("%s is not a known property role", role)
		}
		for _, c := range []phiguard.Class{phiguard.P0, phiguard.P1, phiguard.P2, phiguard.P3} {
			for _, act := range []Action{ActionRead, ActionWrite} {
				a := Actor{TenantID: propTenant, UserID: "SYNTH-user", Role: role, MFAVerified: true}
				o := Object{TenantID: propTenant, Type: "client", ID: "SYNTH-obj", ClientRef: "SYNTH-client"}
				p := Policy{Tenant: switches.Tenant{ID: propTenant}, CareTeam: allOnTeam{}}
				if d := p.Decide(a, act, o, c); d.Allowed || d.Reason != ReasonDenied {
					t.Errorf("%s %s %v = %+v", role, act, c, d)
				}
			}
		}
	}
	for _, r := range []Role{RoleAdmin, RoleClinician, RoleFrontDesk} {
		if PropertyRole(r) {
			t.Errorf("%s counted as a property role", r)
		}
	}
}

const propTenant = "SYNTH-tenant"

type allOnTeam struct{}

func (allOnTeam) OnCareTeam(string, string, string) bool { return true }

// A module role reaches a customer record only through DecideCustomer, and
// only at P0 and P1; Decide still gives it nothing.
func TestDecideCustomerForModuleRoles(t *testing.T) {
	p := Policy{Tenant: switches.Tenant{ID: "t1"}}
	o := Object{TenantID: "t1", Type: "customers", ID: "c1", ClientRef: "c1"}
	for _, r := range []Role{RoleInstructor, RoleTechnician, RoleAttendant, RoleTrainer, RoleMaintenanceTech} {
		a := Actor{TenantID: "t1", UserID: "u1", Role: r, MFAVerified: true}
		if p.Decide(a, ActionRead, o, phiguard.P1).Allowed {
			t.Errorf("%s: Decide allowed a core read", r)
		}
		if !p.DecideCustomer(a, ActionRead, o, phiguard.P1).Allowed {
			t.Errorf("%s: DecideCustomer refused a P1 read", r)
		}
		for _, c := range []phiguard.Class{phiguard.P2, phiguard.P3} {
			if p.DecideCustomer(a, ActionRead, o, c).Allowed {
				t.Errorf("%s: DecideCustomer allowed %v", r, c)
			}
		}
		if p.DecideCustomer(Actor{TenantID: "t2", UserID: "u1", Role: r}, ActionRead, o, phiguard.P1).Allowed {
			t.Errorf("%s: another tenant's actor allowed", r)
		}
	}
	admin := Actor{TenantID: "t1", UserID: "u1", Role: RoleAdmin, MFAVerified: true}
	if p.DecideCustomer(admin, ActionRead, o, phiguard.P2) != p.Decide(admin, ActionRead, o, phiguard.P2) {
		t.Error("a core role's decision changed")
	}
}
