package builds

import (
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/suitewords"
)

// Every product has its assembly, named as the product, in the same order.
func TestEveryProductHasItsAssembly(t *testing.T) {
	all := All()
	if len(all) != len(build.All()) {
		t.Fatalf("%d assemblies, %d products", len(all), len(build.All()))
	}
	for i, p := range build.All() {
		b := all[i]
		if b.Name != string(p) || b.Profile() != p {
			t.Errorf("assembly %d is %q (%q), want %q", i, b.Name, b.Profile(), p)
		}
		if got, ok := Find(string(p)); !ok || got.Name != b.Name {
			t.Errorf("Find(%q)", p)
		}
	}
	if _, ok := Find("SYNTH"); ok {
		t.Error("an unknown assembly was found")
	}
	if Names("|")[:len("neutral|clinic")] != "neutral|clinic" {
		t.Error(Names("|"))
	}
}

// A build that offers a suite role (a module role with no core object)
// carries the suite words module, which registers that role's customer
// grants: without it the role is offered but sees no customer, so it
// cannot fill a record's customer. A role with no grant is a property or
// construction role, whose own layer decides.
func TestSuiteRolesHaveTheirGrants(t *testing.T) {
	for _, b := range All() {
		p := b.Profile()
		granted := map[authz.Role]bool{}
		for _, g := range suitewords.Grants(p) {
			granted[g.Role] = true
		}
		for _, r := range p.StaffRoles() {
			switch r {
			case authz.RoleTechnician, authz.RoleAttendant, authz.RoleTrainer:
				if !granted[r] {
					t.Errorf("%s offers %s with no customer grant", b.Name, r)
				}
			}
		}
		if len(granted) > 0 && !module.Has(b.Modules(), suitewords.ModuleName) {
			t.Errorf("%s declares suite grants but does not carry the suitewords module", b.Name)
		}
	}
}
