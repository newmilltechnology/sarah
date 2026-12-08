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
		{SwimSchool, authz.RoleFrontDesk, true}, {SwimSchool, authz.RoleAdmin, true}, {SwimSchool, authz.RoleClinician, false}, {SwimSchool, authz.RoleMaintenanceTech, false},
		{Profile("SYNTH"), authz.RoleAdmin, false},
	}
	for _, c := range cases {
		if got := c.p.Allows(c.r); got != c.want {
			t.Errorf("%q.Allows(%q) = %v", c.p, c.r, got)
		}
	}
}
