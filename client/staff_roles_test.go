package main

import (
	"testing"

	"newmill-platform/client/coreclient"
)

// The add-staff form offers each build's roles in its own words, as before
// for the four first builds.
func TestStaffRoleOptions(t *testing.T) {
	join := func(b string) string {
		out := ""
		for _, o := range staffRoleOptions(b) {
			out += o.Value + "=" + o.Label + ";"
		}
		return out
	}
	for b, want := range map[string]string{
		"":             "clinician=Clinician;front_desk=Front desk;admin=Admin;",
		"clinic":       "clinician=Clinician;front_desk=Front desk;admin=Admin;",
		"property":     "maintenance_tech=Maintenance tech;vendor=Vendor;admin=Admin;",
		"neutral":      "front_desk=Front desk;admin=Admin;",
		"construction": "maintenance_tech=Crew;front_desk=Office;admin=Admin;",
		"autorepair":   "technician=Technician;front_desk=Service advisor;admin=Admin;",
		"petcare":      "attendant=Attendant;front_desk=Front desk;admin=Admin;",
		"fitness":      "trainer=Trainer;front_desk=Front desk;admin=Admin;",
		"vet":          "clinician=Veterinary team;attendant=Kennel attendant;front_desk=Front desk;admin=Admin;",
		"swimschool":   "instructor=Instructor;front_desk=Front desk;admin=Admin;",
		"law":          "front_desk=Staff;admin=Admin;",
		"SYNTH":        "admin=Admin;",
	} {
		if got := join(b); got != want {
			t.Errorf("%q: %s, want %s", b, got, want)
		}
	}
	for b, want := range map[string]bool{"clinic": true, "": true, "allied": true, "vet": true, "homecare": true, "law": false, "trades": false} {
		if got := clinicalBuild(coreclient.Me{Build: b}); got != want {
			t.Errorf("clinicalBuild(%q) = %v", b, got)
		}
	}
}
