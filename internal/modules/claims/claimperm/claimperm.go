// Package claimperm holds the Claims module's declared permission table:
// which role may take which action on claims, remittances, payers and
// coverage. It decides nothing at run time beyond reading the table. Access
// is denied by default: any role or action not listed here is refused.
//
// The core decision (internal/authz through internal/guard) runs first; this
// table runs second; the store last.
//
// RoleBilling is declared here because the brief names a billing role, but
// the core knows only admin, clinician and front_desk (internal/authz and the
// users table's role check). Until the core adds it, the core decision refuses
// a billing actor before this table is read, so its rows have no effect.
package claimperm

import "newmill-platform/internal/authz"

// RoleBilling is the billing staff role this module expects the core to add.
const RoleBilling authz.Role = "billing"

// Action is something an actor may do in the Claims module.
type Action string

// The actions.
const (
	ActionViewClaim      Action = "view_claim"
	ActionCreateClaim    Action = "create_claim"
	ActionEditClaim      Action = "edit_claim"
	ActionSubmitClaim    Action = "submit_claim"
	ActionViewRemit      Action = "view_remit"
	ActionPostRemit      Action = "post_remit" // fetch acknowledgements and remittances and apply them
	ActionViewCoverage   Action = "view_coverage"
	ActionManageCoverage Action = "manage_coverage"
	ActionManagePayers   Action = "manage_payers"
	ActionViewPayers     Action = "view_payers"  // the payer list, to pick one for a claim or a coverage
	ActionCheckFiling    Action = "check_filing" // ClaimsWillBeFiled
)

var (
	roles   = []authz.Role{authz.RoleAdmin, RoleBilling, authz.RoleClinician, authz.RoleFrontDesk}
	actions = []Action{ActionViewClaim, ActionCreateClaim, ActionEditClaim, ActionSubmitClaim, ActionViewRemit,
		ActionPostRemit, ActionViewCoverage, ActionManageCoverage, ActionManagePayers, ActionViewPayers, ActionCheckFiling}
)

type permission struct {
	role            authz.Role
	action          Action
	needsAssignment bool
}

// permissions is the one table Allowed reads.
var permissions = []permission{
	// admin and billing: the whole billing cycle.
	{role: authz.RoleAdmin, action: ActionViewClaim},
	{role: authz.RoleAdmin, action: ActionCreateClaim},
	{role: authz.RoleAdmin, action: ActionEditClaim},
	{role: authz.RoleAdmin, action: ActionSubmitClaim},
	{role: authz.RoleAdmin, action: ActionViewRemit},
	{role: authz.RoleAdmin, action: ActionPostRemit},
	{role: authz.RoleAdmin, action: ActionViewCoverage},
	{role: authz.RoleAdmin, action: ActionManageCoverage},
	{role: authz.RoleAdmin, action: ActionManagePayers},
	{role: authz.RoleAdmin, action: ActionViewPayers},
	{role: authz.RoleAdmin, action: ActionCheckFiling},

	{role: RoleBilling, action: ActionViewClaim},
	{role: RoleBilling, action: ActionCreateClaim},
	{role: RoleBilling, action: ActionEditClaim},
	{role: RoleBilling, action: ActionSubmitClaim},
	{role: RoleBilling, action: ActionViewRemit},
	{role: RoleBilling, action: ActionPostRemit},
	{role: RoleBilling, action: ActionViewCoverage},
	{role: RoleBilling, action: ActionManageCoverage},
	{role: RoleBilling, action: ActionViewPayers},
	{role: RoleBilling, action: ActionCheckFiling},

	// clinician on the client's care team: views their clients' claims,
	// remittances and coverage, and may ask whether claims will be filed.
	{role: authz.RoleClinician, action: ActionViewClaim, needsAssignment: true},
	{role: authz.RoleClinician, action: ActionViewRemit, needsAssignment: true},
	{role: authz.RoleClinician, action: ActionViewCoverage, needsAssignment: true},
	{role: authz.RoleClinician, action: ActionCheckFiling, needsAssignment: true},

	// front_desk: nothing, by default.
}

// Allowed reports whether role may take action. assigned reports whether the
// actor is on the client's care team; it matters for the clinician only.
func Allowed(role authz.Role, assigned bool, action Action) bool {
	for _, p := range permissions {
		if p.role != role || p.action != action {
			continue
		}
		if p.needsAssignment && !assigned {
			continue
		}
		return true
	}
	return false
}

// Row is one combination of role, assigned and action with its answer.
type Row struct {
	Role     authz.Role
	Assigned bool
	Action   Action
	Allowed  bool
}

// Table returns every combination for the four roles this module knows, in
// declaration order, not assigned before assigned.
func Table() []Row {
	rows := make([]Row, 0, len(roles)*2*len(actions))
	for _, role := range roles {
		for _, assigned := range []bool{false, true} {
			for _, action := range actions {
				rows = append(rows, Row{Role: role, Assigned: assigned, Action: action, Allowed: Allowed(role, assigned, action)})
			}
		}
	}
	return rows
}

// Actions returns every action in declaration order. The caller gets a fresh
// slice.
func Actions() []Action { return append([]Action(nil), actions...) }
