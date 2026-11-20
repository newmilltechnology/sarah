package claimperm

import (
	"testing"

	"newmill-platform/internal/authz"
)

func TestTableExactly(t *testing.T) {
	all := map[Action]bool{}
	for _, a := range Actions() {
		all[a] = true
	}
	billing := map[Action]bool{}
	for a := range all {
		billing[a] = a != ActionManagePayers
	}
	clinicianAssigned := map[Action]bool{ActionViewClaim: true, ActionViewRemit: true, ActionViewCoverage: true, ActionCheckFiling: true}
	for _, r := range Table() {
		var want bool
		switch r.Role {
		case authz.RoleAdmin:
			want = true
		case RoleBilling:
			want = billing[r.Action]
		case authz.RoleClinician:
			want = r.Assigned && clinicianAssigned[r.Action]
		case authz.RoleFrontDesk:
			want = false
		default:
			t.Fatalf("unexpected role %q", r.Role)
		}
		if r.Allowed != want {
			t.Errorf("%s assigned=%v %s = %v, want %v", r.Role, r.Assigned, r.Action, r.Allowed, want)
		}
	}
	if len(Table()) != 4*2*len(Actions()) {
		t.Fatalf("table has %d rows", len(Table()))
	}
}

func TestDenyByDefault(t *testing.T) {
	for _, role := range []authz.Role{"", "SYNTH-role", "ADMIN"} {
		for _, a := range Actions() {
			if Allowed(role, true, a) {
				t.Errorf("%q allowed %s", role, a)
			}
		}
	}
	if Allowed(authz.RoleAdmin, true, "SYNTH-action") || Allowed(authz.RoleAdmin, true, "") {
		t.Error("unknown action allowed")
	}
}
