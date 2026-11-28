// Package custperm holds the declared permission table for a customer record.
// It states which role may do what to which group of fields. It decides
// nothing at run time and calls no core package: the core's authorization
// layer reads this table. Access is denied by default, so any role, group or
// action that is not listed here is refused.
//
// The customers base declares its own grants (Base): admin and front desk on
// the contact and documents groups. A layer adds its own groups and roles
// (the clinical layer: the clinician rows and the intake and consent_status
// groups) through the customers registry, which builds a Set from Base and
// every layer's grants.
package custperm

import "newmill-platform/internal/authz"

// Group is a set of customer record fields that share a purpose. A layer may
// name groups of its own (the clinical layer's "intake").
type Group string

const (
	// GroupContact is the customer's name, contact details, preferences and
	// emergency contact.
	GroupContact Group = "contact"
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
	groups  = []Group{GroupContact, GroupDocuments}
	actions = []Action{ActionRead, ActionWrite, ActionUpload, ActionArchive}
)

// Grant is one granted row: Role may take Action on Group. NeedsAssignment
// marks a grant that holds only while the actor is assigned to the customer
// (the clinical layer: on the care team), as the registry's assignment rule
// says; with no such rule set, a grant that needs assignment never holds.
type Grant struct {
	Role            authz.Role
	Group           Group
	Action          Action
	NeedsAssignment bool
}

// base is the customers base's own table. Anything not granted here or by a
// layer is denied.
var base = []Grant{
	// admin: reads the record broadly, edits contact details, archives.
	{Role: authz.RoleAdmin, Group: GroupContact, Action: ActionRead},
	{Role: authz.RoleAdmin, Group: GroupContact, Action: ActionWrite},
	{Role: authz.RoleAdmin, Group: GroupDocuments, Action: ActionRead},
	{Role: authz.RoleAdmin, Group: GroupContact, Action: ActionArchive},
	{Role: authz.RoleAdmin, Group: GroupDocuments, Action: ActionArchive},

	// front desk: keeps contact details and uploads documents.
	{Role: authz.RoleFrontDesk, Group: GroupContact, Action: ActionRead},
	{Role: authz.RoleFrontDesk, Group: GroupContact, Action: ActionWrite},
	{Role: authz.RoleFrontDesk, Group: GroupDocuments, Action: ActionUpload},
}

// Base returns a copy of the customers base's own grants.
func Base() []Grant {
	out := make([]Grant, len(base))
	copy(out, base)
	return out
}

// Set is a permission table: grants from the base and from layers. A Set is
// read only once built and safe for concurrent use.
type Set struct {
	grants []Grant
}

// NewSet returns a Set holding every grant of every list, in order.
func NewSet(lists ...[]Grant) *Set {
	s := &Set{}
	for _, l := range lists {
		s.grants = append(s.grants, l...)
	}
	return s
}

// Allowed reports whether role may take action on group. assigned is asked
// only when the matching grant needs assignment; nil means not assigned. An
// unknown role, group or action is denied.
func (s *Set) Allowed(role authz.Role, assigned func() bool, group Group, action Action) bool {
	if s == nil {
		return false
	}
	asked, isAssigned := false, false
	for _, p := range s.grants {
		if p.Role != role || p.Group != group || p.Action != action {
			continue
		}
		if p.NeedsAssignment {
			if !asked {
				asked = true
				isAssigned = assigned != nil && assigned()
			}
			if !isAssigned {
				continue
			}
		}
		return true
	}
	return false
}

// Allowed reports whether role may take action on group under the base
// table alone. assigned changes nothing there: no base grant needs
// assignment.
func Allowed(role authz.Role, assigned bool, group Group, action Action) bool {
	return NewSet(base).Allowed(role, func() bool { return assigned }, group, action)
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

// Table returns every combination of role, assigned, group and action of the
// base table for the three known roles: admin, then clinician, then
// front_desk; not assigned before assigned; then the base groups and the
// actions in the order they are declared.
func Table() []Row {
	return NewSet(base).Rows(groups)
}

// Rows returns every combination for the three known roles over the given
// groups, answered by this Set, in Table's order.
func (s *Set) Rows(gs []Group) []Row {
	rows := make([]Row, 0, len(roles)*2*len(gs)*len(actions))
	for _, role := range roles {
		for _, assigned := range []bool{false, true} {
			a := assigned
			for _, group := range gs {
				for _, action := range actions {
					rows = append(rows, Row{
						Role:     role,
						Assigned: assigned,
						Group:    group,
						Action:   action,
						Allowed:  s.Allowed(role, func() bool { return a }, group, action),
					})
				}
			}
		}
	}
	return rows
}
