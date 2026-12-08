// Package authz is the core authorization policy for newmill-platform. It
// decides whether an actor may read or write an object of a given PHI class
// under a tenant's switches, and what the caller should audit. Deny by
// default: any access no rule allows is refused. The package is pure: no
// database, no network, no files, and it does not write audit records
// itself.
package authz

import (
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Role is a staff role. Any other value is an unknown role.
type Role string

// The clinic roles, and the two property roles (Nicky, 2026-11-20: the
// property build's first test is one maintenance tech). Decide denies the
// property roles everything; the property module authorizes its own objects.
const (
	RoleAdmin     Role = "admin"
	RoleClinician Role = "clinician"
	RoleFrontDesk Role = "front_desk"

	RoleMaintenanceTech Role = "maintenance_tech"
	RoleVendor          Role = "vendor"

	// The suites' field and service roles (2026-12-08): an instructor (swim
	// school), a technician (trades, auto repair), an attendant (pet care) and
	// a trainer (fitness). Like the property roles, Decide gives them no core
	// object; each module grants its own, and the customers base grants what
	// a layer registers for them.
	RoleInstructor Role = "instructor"
	RoleTechnician Role = "technician"
	RoleAttendant  Role = "attendant"
	RoleTrainer    Role = "trainer"
)

// ModuleRole reports whether r is a role the core gives no object of its
// own: the property roles and the suites' roles. Their modules decide.
func ModuleRole(r Role) bool {
	switch r {
	case RoleMaintenanceTech, RoleVendor, RoleInstructor, RoleTechnician, RoleAttendant, RoleTrainer:
		return true
	}
	return false
}

// PropertyRole reports whether r is one of the two property roles.
func PropertyRole(r Role) bool { return r == RoleMaintenanceTech || r == RoleVendor }

// KnownRole reports whether r is any role this core knows.
func KnownRole(r Role) bool {
	switch r {
	case RoleAdmin, RoleClinician, RoleFrontDesk, RoleMaintenanceTech, RoleVendor,
		RoleInstructor, RoleTechnician, RoleAttendant, RoleTrainer:
		return true
	}
	return false
}

// Action is what the actor wants to do. Any other value is an unknown action.
type Action string

// The two actions.
const (
	ActionRead  Action = "read"
	ActionWrite Action = "write"
)

// Actor is who is asking.
type Actor struct {
	TenantID    string
	UserID      string
	Role        Role
	Disabled    bool
	MFAVerified bool
}

// Object is what is asked about. ClientRef is the client the record belongs
// to, empty for records not about a client. AuthorUserID is the user who
// wrote the record, empty when creating a new one.
type Object struct {
	TenantID     string
	Type         string
	ID           string
	ClientRef    string
	AuthorUserID string
}

// CareTeam reports care-team membership. Implementations are supplied by the
// caller; a nil CareTeam in a Policy means nobody is on any care team.
type CareTeam interface {
	OnCareTeam(tenantID, clinicianUserID, clientRef string) bool
}

// Policy is the rule set Decide applies: the tenant the decision is for and
// the care-team source.
type Policy struct {
	Tenant   switches.Tenant
	CareTeam CareTeam
}

// Reason is a short code explaining a Decision. Every denial carries the
// reason of the rule that refused it; an allowed decision carries
// ReasonAllowed.
type Reason string

// The reasons a Decision can carry.
const (
	ReasonAllowed       Reason = "allowed"
	ReasonDenied        Reason = "denied"
	ReasonCrossTenant   Reason = "cross_tenant"
	ReasonDisabled      Reason = "disabled"
	ReasonNoActor       Reason = "no_actor"
	ReasonUnknownRole   Reason = "unknown_role"
	ReasonUnknownAction Reason = "unknown_action"
	ReasonUnknownClass  Reason = "unknown_class"
	ReasonMFARequired   Reason = "mfa_required"
)

// Audit actions carried on a Decision. This package does not write audit
// records; the caller records Decision.AuditAction.
const (
	AuditAllow = "authz.allow"
	AuditDeny  = "authz.deny"
)

// Decision says whether access was allowed, why, and what the caller should
// audit. Audit is true for every denial and every write; for an allowed read
// it follows the tenant's audit_reads switch.
type Decision struct {
	Allowed     bool
	Reason      Reason
	AuditAction string
	Audit       bool
}

// Decide applies the rules in a fixed order; the first rule that matches
// decides, and anything no rule allows is denied.
func (p Policy) Decide(a Actor, act Action, o Object, c phiguard.Class) Decision {
	deny := func(r Reason) Decision {
		return Decision{Allowed: false, Reason: r, AuditAction: AuditDeny, Audit: true}
	}
	allow := func() Decision {
		audit := act == ActionWrite || p.Tenant.Switches.AuditReads == switches.Full
		return Decision{Allowed: true, Reason: ReasonAllowed, AuditAction: AuditAllow, Audit: audit}
	}

	// a. Actor, object and policy tenants must all be set and equal.
	if a.TenantID == "" || o.TenantID == "" || p.Tenant.ID == "" ||
		a.TenantID != o.TenantID || a.TenantID != p.Tenant.ID {
		return deny(ReasonCrossTenant)
	}
	// b. A disabled or anonymous actor never gets through.
	if a.Disabled {
		return deny(ReasonDisabled)
	}
	if a.UserID == "" {
		return deny(ReasonNoActor)
	}
	// c. Role, action and class must all be known.
	switch a.Role {
	case RoleAdmin, RoleClinician, RoleFrontDesk:
	case RoleMaintenanceTech, RoleVendor, RoleInstructor, RoleTechnician, RoleAttendant, RoleTrainer:
		// Known, but no core object of any class is theirs.
		return deny(ReasonDenied)
	default:
		return deny(ReasonUnknownRole)
	}
	switch act {
	case ActionRead, ActionWrite:
	default:
		return deny(ReasonUnknownAction)
	}
	switch c {
	case phiguard.P0, phiguard.P1, phiguard.P2, phiguard.P3:
	default:
		return deny(ReasonUnknownClass)
	}
	// d. A tenant with the mfa switch at Full demands verified MFA.
	if p.Tenant.Switches.MFA == switches.Full && !a.MFAVerified {
		return deny(ReasonMFARequired)
	}
	// e. On the care team: the record names a client and the care-team
	// source puts this actor on that client's team.
	onTeam := o.ClientRef != "" && p.CareTeam != nil &&
		p.CareTeam.OnCareTeam(a.TenantID, a.UserID, o.ClientRef)

	switch c {
	case phiguard.P0:
		// f. P0: read for everyone; write for admin only.
		if act == ActionWrite && a.Role != RoleAdmin {
			return deny(ReasonDenied)
		}
		return allow()
	case phiguard.P1:
		// g. P1: admin and front_desk read and write; clinician on the
		// care team, or read alone when min_necessary is Lower.
		if a.Role == RoleClinician && !p.clinicianMay(act, onTeam) {
			return deny(ReasonDenied)
		}
		return allow()
	case phiguard.P2:
		// h. P2: front_desk always denied; admin read only; clinician as
		// for P1.
		if a.Role == RoleFrontDesk {
			return deny(ReasonDenied)
		}
		if a.Role == RoleAdmin {
			// The one narrow allowance (Nicky, 2026-11-20): an admin, who
			// does the billing for now, may write the diagnosis codes on a
			// claim. No other P2 write by an admin is allowed.
			if act == ActionWrite && o.Type != ObjectClaimDiagnosis {
				return deny(ReasonDenied)
			}
			return allow()
		}
		// Only admin (later a billing role) writes claim diagnosis codes.
		if o.Type == ObjectClaimDiagnosis && act == ActionWrite {
			return deny(ReasonDenied)
		}
		if p.clinicianMay(act, onTeam) {
			return allow()
		}
		return deny(ReasonDenied)
	case phiguard.P3:
		// i. P3: only a clinician on the care team, and only when creating
		// or reading or writing their own record. No switch loosens P3.
		if a.Role != RoleClinician || !onTeam {
			return deny(ReasonDenied)
		}
		if o.AuthorUserID != "" && o.AuthorUserID != a.UserID {
			return deny(ReasonDenied)
		}
		return allow()
	default:
		return deny(ReasonDenied)
	}
}

// clinicianMay reports whether a clinician may do act on a P1 or P2 record:
// on the care team covers read and write; off the team, min_necessary at
// Lower allows read alone, never write.
func (p Policy) clinicianMay(act Action, onTeam bool) bool {
	if onTeam {
		return true
	}
	return act == ActionRead && p.Tenant.Switches.MinNecessary == switches.Lower
}

// ObjectClaimDiagnosis is the object type of the diagnosis codes on an
// insurance claim (P2). It carries the one narrow P2 write allowance: an
// admin may write it (billing, for now); every other role may not.
const ObjectClaimDiagnosis = "claim_diagnosis"

// DecideCustomer is Decide for the customers base's own records, the one
// place a module role (ModuleRole) may reach a core object: a module role
// passes every check Decide makes (tenants, actor, known action and class,
// MFA) and then reads or writes P0 and P1 only, with the customers
// module's own permission table (the grants a layer registers) as the
// real gate; P2 and P3 stay denied. Every other role gets Decide. Only the
// customers module calls it; every other module keeps Decide, which
// denies module roles everything.
func (p Policy) DecideCustomer(a Actor, act Action, o Object, c phiguard.Class) Decision {
	if !ModuleRole(a.Role) {
		return p.Decide(a, act, o, c)
	}
	asDesk := a
	asDesk.Role = RoleFrontDesk
	d := p.Decide(asDesk, act, o, c)
	if !d.Allowed {
		return d
	}
	if c != phiguard.P0 && c != phiguard.P1 {
		return Decision{Allowed: false, Reason: ReasonDenied, AuditAction: AuditDeny, Audit: true}
	}
	return d
}
