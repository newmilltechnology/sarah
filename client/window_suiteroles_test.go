package main

import (
	"testing"

	"newmill-platform/client/coreclient"
)

// The suites' record modules show their link to core's suite roles
// (main 0859def) where the module grants them its records, and to no
// other module role. A module a build lacks is not registered and is
// skipped.
func TestSuiteRoleLinks(t *testing.T) {
	shown := func(name string, role string) (bool, bool) {
		for _, m := range windowModules {
			if m.Name == name {
				return m.Show == nil || m.Show(coreclient.Me{Role: role}), true
			}
		}
		return false, false
	}
	for _, c := range []struct {
		module, role string
		want         bool
	}{
		{"vehicles", "technician", true}, {"inspections", "technician", true}, {"parts", "technician", true},
		{"equipment", "technician", true}, {"vehicles", "maintenance_tech", false}, {"equipment", "attendant", false},
		{"kennels", "attendant", true}, {"kennels", "clinician", true}, {"kennels", "technician", false},
		{"kennels", "maintenance_tech", false}, {"workouts", "trainer", true}, {"workouts", "attendant", false},
		{"druglog", "attendant", false}, {"injectables", "trainer", false}, {"credentials", "technician", false},
		{"vehicles", "vendor", false}, {"workouts", "instructor", false},
	} {
		got, ok := shown(c.module, c.role)
		if !ok {
			continue
		}
		if got != c.want {
			t.Errorf("%s for %s: shown %v", c.module, c.role, got)
		}
	}
}
