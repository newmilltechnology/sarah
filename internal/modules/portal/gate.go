package portal

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// ClientAccess answers the two questions the role gate asks about a client,
// so this package never reaches into the Client Record module. Both answer
// false, not an error, for a client that does not exist or that the actor
// may not see.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type ClientAccess interface {
	// ClientVisible reports whether the client exists in the actor's clinic
	// and the actor may see it.
	ClientVisible(ctx context.Context, a authz.Actor, clientID string) (bool, error)
	// OnCareTeam reports whether the actor is on the client's care team.
	OnCareTeam(ctx context.Context, a authz.Actor, clientID string) (bool, error)
}

// RoleGate is the portal's staff policy. Deny by default: an operation, a
// role or an actor not listed here is refused, and so is every actor that is
// disabled, has not passed MFA or lacks ids.
//
//	make link, revoke link       admin, front desk (client visible)
//	list submissions (status)    admin, front desk (client visible); clinician on the care team
//	read submission (answers)    admin (client visible); clinician on the care team
//	list forms                   admin, front desk, clinician
//	add form                     admin
//	list, decide booking requests admin, front desk
//
// Clinical layer (plan v2): intake, moves there; wording left as is.
type RoleGate struct {
	Clients ClientAccess
}

var _ StaffGate = RoleGate{}

type rule struct {
	roles map[authz.Role]bool
	// visible: the client must be visible to the actor (roles listed).
	visible bool
	// careTeam: a clinician must be on the client's care team.
	careTeam bool
}

func roles(rs ...authz.Role) map[authz.Role]bool {
	m := map[authz.Role]bool{}
	for _, r := range rs {
		m[r] = true
	}
	return m
}

var rules = map[StaffOp]rule{
	OpMakeLink:        {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk), visible: true},
	OpRevokeLink:      {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk), visible: true},
	OpListSubmissions: {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk), visible: true, careTeam: true},
	OpReadSubmission:  {roles: roles(authz.RoleAdmin), visible: true, careTeam: true},
	OpListForms:       {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleClinician)},
	OpAddForm:         {roles: roles(authz.RoleAdmin)},
	OpListBookings:    {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk)},
	OpDecideBooking:   {roles: roles(authz.RoleAdmin, authz.RoleFrontDesk)},
}

// Allow implements StaffGate.
func (g RoleGate) Allow(ctx context.Context, a authz.Actor, op StaffOp, clientID string) (bool, error) {
	if a.Disabled || !a.MFAVerified || !ids.IsUUID(a.TenantID) || !ids.IsUUID(a.UserID) {
		return false, nil
	}
	r, ok := rules[op]
	if !ok {
		return false, nil
	}
	clientOp := r.visible || r.careTeam
	if clientOp && (g.Clients == nil || !ids.IsUUID(clientID)) {
		return false, nil
	}
	if r.roles[a.Role] {
		if !r.visible {
			return true, nil
		}
		return g.Clients.ClientVisible(ctx, a, clientID)
	}
	if r.careTeam && a.Role == authz.RoleClinician {
		return g.Clients.OnCareTeam(ctx, a, clientID)
	}
	return false, nil
}
