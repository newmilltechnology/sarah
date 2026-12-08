package build

import (
	"errors"
	"testing"

	"newmill-platform/internal/authz"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Profile{"": Clinic, "clinic": Clinic, "property": Property, "neutral": Neutral, "construction": Construction, "swimschool": SwimSchool} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"Clinic", "SYNTH", " property"} {
		if _, err := Parse(bad); !errors.Is(err, ErrUnknown) {
			t.Errorf("Parse(%q) = %v", bad, err)
		}
	}
}

func TestRolesPerProfile(t *testing.T) {
	cases := []struct {
		p    Profile
		r    authz.Role
		want bool
	}{
		{Clinic, authz.RoleClinician, true}, {Clinic, authz.RoleFrontDesk, true}, {Clinic, authz.RoleAdmin, true},
		{Clinic, authz.RoleMaintenanceTech, false}, {Clinic, authz.RoleVendor, false},
		{"", authz.RoleClinician, true}, {"", authz.RoleVendor, false},
		{Property, authz.RoleMaintenanceTech, true}, {Property, authz.RoleVendor, true}, {Property, authz.RoleAdmin, true},
		{Property, authz.RoleClinician, false}, {Property, authz.RoleFrontDesk, false},
		{Neutral, authz.RoleFrontDesk, true}, {Neutral, authz.RoleAdmin, true},
		{Neutral, authz.RoleClinician, false}, {Neutral, authz.RoleMaintenanceTech, false}, {Neutral, authz.RoleVendor, false},
		{Construction, authz.RoleMaintenanceTech, true}, {Construction, authz.RoleFrontDesk, true}, {Construction, authz.RoleAdmin, true},
		{Construction, authz.RoleVendor, false}, {Construction, authz.RoleClinician, false},
		{SwimSchool, authz.RoleInstructor, true}, {SwimSchool, authz.RoleFrontDesk, true}, {SwimSchool, authz.RoleAdmin, true},
		{SwimSchool, authz.RoleClinician, false}, {SwimSchool, authz.RoleMaintenanceTech, false},
		{Trades, authz.RoleTechnician, true}, {Trades, authz.RoleMaintenanceTech, false}, {AutoRepair, authz.RoleTechnician, true},
		{PetCare, authz.RoleAttendant, true}, {PetCare, authz.RoleMaintenanceTech, false}, {Vet, authz.RoleAttendant, true},
		{Fitness, authz.RoleTrainer, true}, {Fitness, authz.RoleTechnician, false}, {Clinic, authz.RoleTechnician, false},
		{Neutral, authz.RoleTrainer, false}, {Construction, authz.RoleTechnician, false},
		{Profile("SYNTH"), authz.RoleAdmin, false},
	}
	for _, c := range cases {
		if got := c.p.Allows(c.r); got != c.want {
			t.Errorf("%q.Allows(%q) = %v", c.p, c.r, got)
		}
	}
}

// Every suite parses, offers the admin, and names its roles in its own
// words; a suite with no clinical layer never offers the clinician, whose
// customer access comes only from that layer.
func TestSuites(t *testing.T) {
	clinical := map[Profile]bool{Clinic: true, Allied: true, MedSpa: true, HomeCare: true, Vet: true}
	for _, p := range All() {
		if got, err := Parse(string(p)); err != nil || got != p {
			t.Errorf("Parse(%q) = %q, %v", p, got, err)
		}
		if !p.Allows(authz.RoleAdmin) || p.RoleLabel(authz.RoleAdmin) != "Admin" {
			t.Errorf("%s: admin", p)
		}
		if p.Allows(authz.RoleClinician) != clinical[p] {
			t.Errorf("%s: clinician offered %v", p, p.Allows(authz.RoleClinician))
		}
	}
	for _, c := range []struct {
		p    Profile
		r    authz.Role
		want string
	}{
		{Clinic, authz.RoleClinician, "Clinician"}, {"", authz.RoleFrontDesk, "Front desk"}, {Property, authz.RoleMaintenanceTech, "Maintenance tech"},
		{Construction, authz.RoleMaintenanceTech, "Crew"}, {Construction, authz.RoleFrontDesk, "Office"},
		{AutoRepair, authz.RoleTechnician, "Technician"}, {AutoRepair, authz.RoleFrontDesk, "Service advisor"},
		{HomeCare, authz.RoleClinician, "Caregiver"}, {Fitness, authz.RoleTrainer, "Trainer"}, {Fitness, authz.RoleFrontDesk, "Front desk"},
		{PetCare, authz.RoleAttendant, "Attendant"}, {Vet, authz.RoleAttendant, "Kennel attendant"}, {SwimSchool, authz.RoleInstructor, "Instructor"},
	} {
		if got := c.p.RoleLabel(c.r); got != c.want {
			t.Errorf("%q.RoleLabel(%q) = %q, want %q", c.p, c.r, got, c.want)
		}
	}
	if len(Profile("SYNTH").StaffRoles()) != 0 {
		t.Error("an unknown profile offers roles")
	}
}
