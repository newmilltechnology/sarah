package authz

import (
	"testing"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

type everyoneOnTeam struct{}

func (everyoneOnTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool { return true }

func TestClaimDiagnosisWriteAllowance(t *testing.T) {
	const tenant = "4c4c4c4c-0000-4000-8000-000000000001"
	p := Policy{Tenant: switches.Tenant{ID: tenant, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: everyoneOnTeam{}}
	actor := func(r Role) Actor {
		return Actor{TenantID: tenant, UserID: "4c4c4c4c-0000-4000-8000-0000000000a1", Role: r, MFAVerified: true}
	}
	diag := Object{TenantID: tenant, Type: ObjectClaimDiagnosis, ID: "x", ClientRef: "c"}
	other := Object{TenantID: tenant, Type: "client_note", ID: "x", ClientRef: "c"}
	cases := []struct {
		name string
		a    Actor
		act  Action
		o    Object
		want bool
	}{
		{"admin writes claim diagnosis", actor(RoleAdmin), ActionWrite, diag, true},
		{"admin reads claim diagnosis", actor(RoleAdmin), ActionRead, diag, true},
		{"admin still may not write other P2", actor(RoleAdmin), ActionWrite, other, false},
		{"clinician on the team may not write claim diagnosis", actor(RoleClinician), ActionWrite, diag, false},
		{"clinician on the team still writes other P2", actor(RoleClinician), ActionWrite, other, true},
		{"clinician reads claim diagnosis on the team", actor(RoleClinician), ActionRead, diag, true},
		{"front desk may not write claim diagnosis", actor(RoleFrontDesk), ActionWrite, diag, false},
		{"front desk may not read claim diagnosis", actor(RoleFrontDesk), ActionRead, diag, false},
		{"admin without MFA is refused", Actor{TenantID: tenant, UserID: "u", Role: RoleAdmin}, ActionWrite, diag, false},
	}
	for _, c := range cases {
		if got := p.Decide(c.a, c.act, c.o, phiguard.P2).Allowed; got != c.want {
			t.Errorf("%s: allowed = %v, want %v", c.name, got, c.want)
		}
	}
}
