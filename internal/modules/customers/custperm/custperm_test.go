package custperm

import (
	"testing"

	"newmill-platform/internal/authz"
)

// wantCase is one combination with the answer written out by hand, so the
// test does not lean on Table or on the permission table itself.
type wantCase struct {
	role     authz.Role
	assigned bool
	group    Group
	action   Action
	want     bool
}

func TestAllowedEveryCombination(t *testing.T) {
	cases := []wantCase{
		// admin, not assigned
		{"admin", false, GroupContact, ActionRead, true},
		{"admin", false, GroupContact, ActionWrite, true},
		{"admin", false, GroupContact, ActionUpload, false},
		{"admin", false, GroupContact, ActionArchive, true},
		{"admin", false, GroupDocuments, ActionRead, true},
		{"admin", false, GroupDocuments, ActionWrite, false},
		{"admin", false, GroupDocuments, ActionUpload, false},
		{"admin", false, GroupDocuments, ActionArchive, true},

		// admin, assigned
		{"admin", true, GroupContact, ActionRead, true},
		{"admin", true, GroupContact, ActionWrite, true},
		{"admin", true, GroupContact, ActionUpload, false},
		{"admin", true, GroupContact, ActionArchive, true},
		{"admin", true, GroupDocuments, ActionRead, true},
		{"admin", true, GroupDocuments, ActionWrite, false},
		{"admin", true, GroupDocuments, ActionUpload, false},
		{"admin", true, GroupDocuments, ActionArchive, true},

		// clinician, not on the care team
		{"clinician", false, GroupContact, ActionRead, false},
		{"clinician", false, GroupContact, ActionWrite, false},
		{"clinician", false, GroupContact, ActionUpload, false},
		{"clinician", false, GroupContact, ActionArchive, false},
		{"clinician", false, GroupDocuments, ActionRead, false},
		{"clinician", false, GroupDocuments, ActionWrite, false},
		{"clinician", false, GroupDocuments, ActionUpload, false},
		{"clinician", false, GroupDocuments, ActionArchive, false},

		// clinician, on the care team: the base grants a clinician nothing (the
		// clinical layer adds its rows)
		{"clinician", true, GroupContact, ActionRead, false},
		{"clinician", true, GroupContact, ActionWrite, false},
		{"clinician", true, GroupContact, ActionUpload, false},
		{"clinician", true, GroupContact, ActionArchive, false},
		{"clinician", true, GroupDocuments, ActionRead, false},
		{"clinician", true, GroupDocuments, ActionWrite, false},
		{"clinician", true, GroupDocuments, ActionUpload, false},
		{"clinician", true, GroupDocuments, ActionArchive, false},

		// front desk, not assigned
		{"front_desk", false, GroupContact, ActionRead, true},
		{"front_desk", false, GroupContact, ActionWrite, true},
		{"front_desk", false, GroupContact, ActionUpload, false},
		{"front_desk", false, GroupContact, ActionArchive, false},
		{"front_desk", false, GroupDocuments, ActionRead, false},
		{"front_desk", false, GroupDocuments, ActionWrite, false},
		{"front_desk", false, GroupDocuments, ActionUpload, true},
		{"front_desk", false, GroupDocuments, ActionArchive, false},

		// front desk, assigned
		{"front_desk", true, GroupContact, ActionRead, true},
		{"front_desk", true, GroupContact, ActionWrite, true},
		{"front_desk", true, GroupContact, ActionUpload, false},
		{"front_desk", true, GroupContact, ActionArchive, false},
		{"front_desk", true, GroupDocuments, ActionRead, false},
		{"front_desk", true, GroupDocuments, ActionWrite, false},
		{"front_desk", true, GroupDocuments, ActionUpload, true},
		{"front_desk", true, GroupDocuments, ActionArchive, false},

		// SYNTH-unknown, not assigned
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupContact, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionRead, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), false, GroupDocuments, ActionArchive, false},

		// SYNTH-unknown, assigned
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupContact, ActionArchive, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionRead, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionWrite, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionUpload, false},
		{authz.Role("SYNTH-unknown"), true, GroupDocuments, ActionArchive, false},
	}

	// Three known roles plus SYNTH-unknown, both assigned values, four groups
	// and four actions.
	if want := (len(roles) + 1) * 2 * len(groups) * len(actions); len(cases) != want {
		t.Fatalf("got %d cases, want every combination of role, assigned, group and action (%d)", len(cases), want)
	}

	for _, c := range cases {
		if got := Allowed(c.role, c.assigned, c.group, c.action); got != c.want {
			t.Errorf("Allowed(%q, %v, %q, %q) = %v, want %v", c.role, c.assigned, c.group, c.action, got, c.want)
		}
	}
}

func TestTableAgreesWithAllowed(t *testing.T) {
	rows := Table()
	if want := len(roles) * 2 * len(groups) * len(actions); len(rows) != want {
		t.Fatalf("Table returned %d rows, want %d", len(rows), want)
	}
	seen := make(map[rowKey]bool, len(rows))
	for _, row := range rows {
		key := rowKey{row.Role, row.Assigned, row.Group, row.Action}
		if seen[key] {
			t.Errorf("Table returned the combination %+v twice", key)
		}
		seen[key] = true
		if got := Allowed(row.Role, row.Assigned, row.Group, row.Action); got != row.Allowed {
			t.Errorf("row %+v disagrees with Allowed, which returned %v", row, got)
		}
	}
}

// rowKey names a combination without its answer.
type rowKey struct {
	role     authz.Role
	assigned bool
	group    Group
	action   Action
}

func TestTableCoversEveryKnownCombination(t *testing.T) {
	seen := make(map[rowKey]bool, len(Table()))
	for _, row := range Table() {
		seen[rowKey{row.Role, row.Assigned, row.Group, row.Action}] = true
	}
	for _, role := range roles {
		for _, assigned := range []bool{false, true} {
			for _, group := range groups {
				for _, action := range actions {
					key := rowKey{role: role, assigned: assigned, group: group, action: action}
					if !seen[key] {
						t.Errorf("Table is missing the combination %+v", key)
					}
				}
			}
		}
	}
}

func TestClinicianNotAssignedGetsNothing(t *testing.T) {
	for _, group := range groups {
		for _, action := range actions {
			if Allowed(authz.RoleClinician, false, group, action) {
				t.Errorf("clinician not assigned was granted %q over %q", action, group)
			}
		}
	}
	for _, row := range Table() {
		if row.Role == authz.RoleClinician && !row.Assigned && row.Allowed {
			t.Errorf("Table grants a clinician who is not assigned: %+v", row)
		}
	}
}

func TestDenyByDefault(t *testing.T) {
	cases := []struct {
		role     authz.Role
		assigned bool
		group    Group
		action   Action
	}{
		{role: "", assigned: true, group: GroupContact, action: ActionRead},
		{role: authz.RoleAdmin, assigned: true, group: "", action: ActionRead},
		{role: authz.RoleAdmin, assigned: true, group: GroupContact, action: ""},
		{role: authz.RoleAdmin, assigned: true, group: "SYNTH-unknown-group", action: ActionRead},
		{role: authz.RoleAdmin, assigned: true, group: GroupContact, action: "SYNTH-unknown-action"},
		{role: authz.RoleAdmin, assigned: true, group: "SYNTH-unknown-group", action: "SYNTH-unknown-action"},
		{role: authz.RoleClinician, assigned: true, group: "SYNTH-unknown-group", action: ActionRead},
		{role: authz.RoleFrontDesk, assigned: true, group: "intake", action: ActionRead},
		{role: authz.RoleClinician, assigned: true, group: GroupContact, action: ActionRead},
		{role: authz.RoleClinician, assigned: false, group: GroupDocuments, action: ActionUpload},
	}
	for _, c := range cases {
		if Allowed(c.role, c.assigned, c.group, c.action) {
			t.Errorf("Allowed(%q, %v, %q, %q) allowed an undeclared request", c.role, c.assigned, c.group, c.action)
		}
	}
}

func TestSetAssignment(t *testing.T) {
	s := NewSet(Base(), []Grant{{Role: authz.RoleClinician, Group: GroupContact, Action: ActionRead, NeedsAssignment: true}})
	if !s.Allowed(authz.RoleClinician, func() bool { return true }, GroupContact, ActionRead) {
		t.Error("assigned clinician refused a layer's grant")
	}
	if s.Allowed(authz.RoleClinician, func() bool { return false }, GroupContact, ActionRead) {
		t.Error("unassigned clinician allowed")
	}
	if s.Allowed(authz.RoleClinician, nil, GroupContact, ActionRead) {
		t.Error("no assignment rule must mean not assigned")
	}
	calls := 0
	s.Allowed(authz.RoleAdmin, func() bool { calls++; return true }, GroupContact, ActionRead)
	if calls != 0 {
		t.Error("assignment asked for a grant that does not need it")
	}
	var nilSet *Set
	if nilSet.Allowed(authz.RoleAdmin, nil, GroupContact, ActionRead) {
		t.Error("nil set allowed")
	}
}
