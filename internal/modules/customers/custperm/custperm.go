// Package custperm holds the declared permission table for a customer record.
// It states which role may do what to which group of fields. It decides
// nothing at run time and calls no core package: the core's authorization
// layer reads this table. Access is denied by default, so any role, group or
// action that is not listed here is refused.
package custperm

import "newmill-platform/internal/authz"

// Group is a set of customer record fields that share a purpose.
type Group string

const (
	// GroupContact is the customer's name, contact details, preferences and
	// emergency contact.
	GroupContact Group = "contact"
	// GroupIntake is the intake answers together with the consents signed
	// alongside them.
	GroupIntake Group = "intake"
	// GroupConsentStatus is the consent status alone, without the answers.
	GroupConsentStatus Group = "consent_status"
	// GroupDocuments is the documents attached to the record.
	GroupDocuments Group = "documents"
)

// Action is something an actor may do to a group of customer record fields.
type Action string

const (
	// ActionRead reads the fields in the group.
	ActionRead Action = "read"
	// ActionWrite creates or changes the fields in the group.
	ActionWrite Action = "write"
	// ActionUpload attaches files to the record.
	ActionUpload Action = "upload"
	// ActionArchive archives the whole record. Archiving is not scoped to one
	// set of fields, so it carries its own row under every group.
	ActionArchive Action = "archive"
)

// roles, groups and actions in the fixed order Table reports its rows.
var (
	roles   = []authz.Role{authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk}
	groups  = []Group{GroupContact, GroupIntake, GroupConsentStatus, GroupDocuments}
	actions = []Action{ActionRead, ActionWrite, ActionUpload, ActionArchive}
)

// permission is one granted row of the table: role may take action on group.
// needsAssignment marks a grant that holds only while the actor is on the
// customer's care team, which matters for the clinician role alone.
type permission struct {
	role            authz.Role
	group           Group
	action          Action
	needsAssignment bool
}

// permissions is the one table Allowed reads. Anything not granted here is
// denied.
var permissions = []permission{
	// admin: reads the record broadly, edits contact details, archives.
	{role: authz.RoleAdmin, group: GroupContact, action: ActionRead},
	{role: authz.RoleAdmin, group: GroupContact, action: ActionWrite},
	{role: authz.RoleAdmin, group: GroupIntake, action: ActionRead},
	{role: authz.RoleAdmin, group: GroupConsentStatus, action: ActionRead},
	{role: authz.RoleAdmin, group: GroupDocuments, action: ActionRead},
	{role: authz.RoleAdmin, group: GroupContact, action: ActionArchive},
	{role: authz.RoleAdmin, group: GroupIntake, action: ActionArchive},
	{role: authz.RoleAdmin, group: GroupConsentStatus, action: ActionArchive},
	{role: authz.RoleAdmin, group: GroupDocuments, action: ActionArchive},

	// clinician on the customer's care team: reads and edits the customer's
	// record, never archives it.
	{role: authz.RoleClinician, group: GroupContact, action: ActionRead, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupContact, action: ActionWrite, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupIntake, action: ActionRead, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupIntake, action: ActionWrite, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupConsentStatus, action: ActionRead, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupDocuments, action: ActionRead, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupDocuments, action: ActionWrite, needsAssignment: true},
	{role: authz.RoleClinician, group: GroupDocuments, action: ActionUpload, needsAssignment: true},

	// front desk: keeps contact details and uploads documents, and may see
	// consent status, but never reads intake answers.
	{role: authz.RoleFrontDesk, group: GroupContact, action: ActionRead},
	{role: authz.RoleFrontDesk, group: GroupContact, action: ActionWrite},
	{role: authz.RoleFrontDesk, group: GroupConsentStatus, action: ActionRead},
	{role: authz.RoleFrontDesk, group: GroupDocuments, action: ActionUpload},
}

// Allowed reports whether role may take action on group of a customer record.
// assigned reports whether the actor is on the customer's care team; it changes
// the answer for the clinician role only, and nothing for admin or front_desk.
// An unknown role, an empty role, an unknown group and an unknown action are
// all denied.
func Allowed(role authz.Role, assigned bool, group Group, action Action) bool {
	for _, p := range permissions {
		if p.role != role || p.group != group || p.action != action {
			continue
		}
		if p.needsAssignment && !assigned {
			continue
		}
		return true
	}
	return false
}

// Row is one combination of role, assigned, group and action with its answer,
// for the core to generate tests from.
type Row struct {
	Role     authz.Role
	Assigned bool
	Group    Group
	Action   Action
	Allowed  bool
}

// Table returns every combination of role, assigned, group and action for the
// three known roles: admin, then clinician, then front_desk; not assigned
// before assigned; then the groups and actions in the order they are declared.
// Roles outside these three are denied outright and carry no rows.
func Table() []Row {
	rows := make([]Row, 0, len(roles)*2*len(groups)*len(actions))
	for _, role := range roles {
		for _, assigned := range []bool{false, true} {
			for _, group := range groups {
				for _, action := range actions {
					rows = append(rows, Row{
						Role:     role,
						Assigned: assigned,
						Group:    group,
						Action:   action,
						Allowed:  Allowed(role, assigned, group, action),
					})
				}
			}
		}
	}
	return rows
}
