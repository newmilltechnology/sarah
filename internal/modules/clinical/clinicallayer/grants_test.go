package clinicallayer

import (
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custperm"
)

// wantCase is one combination with the answer written out by hand: the
// customers permission table exactly as it stood before the split (plan v2
// step 2), which the base grants and this layer's must still give together.
type wantCase struct {
	role     authz.Role
	assigned bool
	group    custperm.Group
	action   custperm.Action
	want     bool
}

const (
	GroupContact   = custperm.GroupContact
	GroupDocuments = custperm.GroupDocuments
	ActionRead     = custperm.ActionRead
	ActionWrite    = custperm.ActionWrite
	ActionUpload   = custperm.ActionUpload
	ActionArchive  = custperm.ActionArchive
)

func TestBaseAndLayerGiveTheOldTable(t *testing.T) {
	cases := []wantCase{
		// admin, not assigned
		{"admin", false, GroupContact, ActionRead, true},
		{"admin", false, GroupContact, ActionWrite, true},
		{"admin", false, GroupContact, ActionUpload, false},
		{"admin", false, GroupContact, ActionArchive, true},
		{"admin", false, GroupIntake, ActionRead, true},
		{"admin", false, GroupIntake, ActionWrite, false},
		{"admin", false, GroupIntake, ActionUpload, false},
		{"admin", false, GroupIntake, ActionArchive, true},
		{"admin", false, GroupConsentStatus, ActionRead, true},
		{"admin", false, GroupConsentStatus, ActionWrite, false},
		{"admin", false, GroupConsentStatus, ActionUpload, false},
		{"admin", false, GroupConsentStatus, ActionArchive, true},
		{"admin", false, GroupDocuments, ActionRead, true},
		{"admin", false, GroupDocuments, ActionWrite, false},
		{"admin", false, GroupDocuments, ActionUpload, false},
		{"admin", false, GroupDocuments, ActionArchive, true},

		// admin, assigned
		{"admin", true, GroupContact, ActionRead, true},
		{"admin", true, GroupContact, ActionWrite, true},
		{"admin", true, GroupContact, ActionUpload, false},
		{"admin", true, GroupContact, ActionArchive, true},
		{"admin", true, GroupIntake, ActionRead, true},
		{"admin", true, GroupIntake, ActionWrite, false},
		{"admin", true, GroupIntake, ActionUpload, false},
		{"admin", true, GroupIntake, ActionArchive, true},
		{"admin", true, GroupConsentStatus, ActionRead, true},
		{"admin", true, GroupConsentStatus, ActionWrite, false},
		{"admin", true, GroupConsentStatus, ActionUpload, false},
		{"admin", true, GroupConsentStatus, ActionArchive, true},
		{"admin", true, GroupDocuments, ActionRead, true},
		{"admin", true, GroupDocuments, ActionWrite, false},
		{"admin", true, GroupDocuments, ActionUpload, false},
		{"admin", true, GroupDocuments, ActionArchive, true},

		// clinician, not on the care team
		{"clinician", false, GroupContact, ActionRead, false},
		{"clinician", false, GroupContact, ActionWrite, false},
		{"clinician", false, GroupContact, ActionUpload, false},
		{"clinician", false, GroupContact, ActionArchive, false},
		{"clinician", false, GroupIntake, ActionRead, false},
		{"clinician", false, GroupIntake, ActionWrite, false},
		{"clinician", false, GroupIntake, ActionUpload, false},
		{"clinician", false, GroupIntake, ActionArchive, false},
		{"clinician", false, GroupConsentStatus, ActionRead, false},
		{"clinician", false, GroupConsentStatus, ActionWrite, false},
		{"clinician", false, GroupConsentStatus, ActionUpload, false},
		{"clinician", false, GroupConsentStatus, ActionArchive, false},
		{"clinician", false, GroupDocuments, ActionRead, false},
		{"clinician", false, GroupDocuments, ActionWrite, false},
		{"clinician", false, GroupDocuments, ActionUpload, false},
		{"clinician", false, GroupDocuments, ActionArchive, false},

		// clinician, on the care team
		{"clinician", true, GroupContact, ActionRead, true},
		{"clinician", true, GroupContact, ActionWrite, true},
		{"clinician", true, GroupContact, ActionUpload, false},
		{"clinician", true, GroupContact, ActionArchive, false},
		{"clinician", true, GroupIntake, ActionRead, true},
		{"clinician", true, GroupIntake, ActionWrite, true},
		{"clinician", true, GroupIntake, ActionUpload, false},
		{"clinician", true, GroupIntake, ActionArchive, false},
		{"clinician", true, GroupConsentStatus, ActionRead, true},
		{"clinician", true, GroupConsentStatus, ActionWrite, false},
		{"clinician", true, GroupConsentStatus, ActionUpload, false},
		{"clinician", true, GroupConsentStatus, ActionArchive, false},
		{"clinician", true, GroupDocuments, ActionRead, true},
		{"clinician", true, GroupDocuments, ActionWrite, true},
		{"clinician", true, GroupDocuments, ActionUpload, true},
		{"clinician", true, GroupDocuments, ActionArchive, false},

		// front desk, not assigned
		{"front_desk", false, GroupContact, ActionRead, true},
		{"front_desk", false, GroupContact, ActionWrite, true},
		{"front_desk", false, GroupContact, ActionUpload, false},
		{"front_desk", false, GroupContact, ActionArchive, false},
		{"front_desk", false, GroupIntake, ActionRead, false},
		{"front_desk", false, GroupIntake, ActionWrite, false},
		{"front_desk", false, GroupIntake, ActionUpload, false},
		{"front_desk", false, GroupIntake, ActionArchive, false},
		{"front_desk", false, GroupConsentStatus, ActionRead, true},
		{"front_desk", false, GroupConsentStatus, ActionWrite, false},
		{"front_desk", false, GroupConsentStatus, ActionUpload, false},
		{"front_desk", false, GroupConsentStatus, ActionArchive, false},
		{"front_desk", false, GroupDocuments, ActionRead, false},
		{"front_desk", false, GroupDocuments, ActionWrite, false},
		{"front_desk", false, GroupDocuments, ActionUpload, true},
		{"front_desk", false, GroupDocuments, ActionArchive, false},

		// front desk, assigned
		{"front_desk", true, GroupContact, ActionRead, true},
		{"front_desk", true, GroupContact, ActionWrite, true},
		{"front_desk", true, GroupContact, ActionUpload, false},
		{"front_desk", true, GroupContact, ActionArchive, false},
		{"front_desk", true, GroupIntake, ActionRead, false},
		{"front_desk", true, GroupIntake, ActionWrite, false},
		{"front_desk", true, GroupIntake, ActionUpload, false},
		{"front_desk", true, GroupIntake, ActionArchive, false},
		{"front_desk", true, GroupConsentStatus, ActionRead, true},
		{"front_desk", true, GroupConsentStatus, ActionWrite, false},
		{"front_desk", true, GroupConsentStatus, ActionUpload, false},
		{"front_desk", true, GroupConsentStatus, ActionArchive, false},
		{"front_desk", true, GroupDocuments, ActionRead, false},
		{"front_desk", true, GroupDocuments, ActionWrite, false},
		{"front_desk", true, GroupDocuments, ActionUpload, true},
		{"front_desk", true, GroupDocuments, ActionArchive, false},

		// SYNTH-unknown, not assigned
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), false, GroupIntake, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupIntake, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupIntake, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupIntake, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), false, GroupConsentStatus, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupConsentStatus, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupConsentStatus, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupConsentStatus, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionArchive, false},

		// SYNTH-unknown, assigned
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), true, GroupIntake, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupIntake, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupIntake, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupIntake, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), true, GroupConsentStatus, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupConsentStatus, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupConsentStatus, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupConsentStatus, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionArchive, false},
	}
	if len(cases) != 4*2*4*4 {
		t.Fatalf("%d cases", len(cases))
	}
	set := custperm.NewSet(custperm.Base(), Grants())
	for _, c := range cases {
		assigned := c.assigned
		if got := set.Allowed(c.role, func() bool { return assigned }, c.group, c.action); got != c.want {
			t.Errorf("Allowed(%q, %v, %q, %q) = %v, want %v", c.role, c.assigned, c.group, c.action, got, c.want)
		}
	}
}
