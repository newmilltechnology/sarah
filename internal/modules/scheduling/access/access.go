// Package access applies the scheduling rules of newmill-platform to a single
// appointment: who may view, book, move, cancel or mark attendance on it, and
// what a clinician may see about an appointment that is not theirs. It is pure:
// no database, no network, no files, and it writes no audit records.
//
// The actor is authz.Actor; this package defines no actor type of its own.
//
// Deny by default: any role, action, tenant relationship or appointment this
// package does not explicitly allow is refused.
//
// Ordering with the core: this package applies the scheduling rules only. The
// caller runs authz.Policy.Decide first, which handles the MFA switch and the
// tenant's other switches, then records the audit for the decision it made. By
// the time Can or ViewFor is called the core has already decided read or write
// and audited it; Can only answers the appointment-scoped scheduling question
// and never reads a switch or writes an audit record itself.
package access

import (
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
)

// Action is something an actor may do to an appointment. Any other value,
// including the empty string, is an unknown action and is refused.
type Action string

// The five scheduling actions.
const (
	// View reads the whole appointment.
	View Action = "view"
	// Book creates an appointment.
	Book Action = "book"
	// Move changes an appointment's time.
	Move Action = "move"
	// Cancel cancels an appointment.
	Cancel Action = "cancel"
	// MarkAttendance records whether the client attended.
	MarkAttendance Action = "mark_attendance"
)

// Can reports whether actor may take action on appt under the scheduling
// rules. It refuses, returning false, whenever:
//
//   - actor is disabled;
//   - actor.TenantID or appt.TenantID is empty, or they differ;
//   - action is not one of View, Book, Move, Cancel or MarkAttendance;
//   - actor.Role is not admin, front_desk, clinician or a suite role.
//
// admin and front_desk may take any action on any appointment of their own
// tenant. A clinician or a suite role (SuiteRole) may take any action on an
// appointment whose StaffID
// equals actor.UserID with both non-empty, and no action on anyone else's
// appointment, even within their own tenant. It applies the scheduling rules
// only; the caller runs authz.Policy.Decide first.
func Can(actor authz.Actor, action Action, appt scheduling.Appointment) bool {
	if actor.Disabled {
		return false
	}
	if actor.TenantID == "" || appt.TenantID == "" || actor.TenantID != appt.TenantID {
		return false
	}
	switch action {
	case View, Book, Move, Cancel, MarkAttendance:
	default:
		return false
	}
	switch actor.Role {
	case authz.RoleAdmin, authz.RoleFrontDesk:
		return true
	case authz.RoleClinician, authz.RoleInstructor, authz.RoleTechnician, authz.RoleAttendant, authz.RoleTrainer:
		return appt.StaffID != "" && appt.StaffID == actor.UserID
	default:
		return false
	}
}

// BusyBlock is a redacted view of an appointment a clinician may not see in
// full: it shows only that their colleague is occupied between Start and End.
// It carries no client reference, status or any other detail, so it is not PHI.
// It holds exactly these three fields.
type BusyBlock struct {
	StaffID string // uuid
	Start   time.Time
	End     time.Time
}

// ViewFor splits appts, in input order, into the appointments actor may see in
// full and the busy blocks actor may see about appointments that are not theirs.
//
// An appointment the actor may View (by Can) is returned whole in full.
// Otherwise a busy block is produced only when every one of these holds:
// actor is not disabled, actor.Role is clinician, actor.TenantID is non-empty
// and equals appt.TenantID, and appt.Status is neither Cancelled nor
// LateCancelled. Everything else is dropped.
//
// So a disabled actor of any role and an actor of an unknown role get nothing
// at all: full and busy both come back empty. It applies the scheduling rules
// only; the caller runs authz.Policy.Decide first.
func ViewFor(actor authz.Actor, appts []scheduling.Appointment) (full []scheduling.Appointment, busy []BusyBlock) {
	return ViewForWith(actor, appts, nil)
}

// ViewForWith is ViewFor with also, a layer's extra rule (schedapi.Layer):
// an appointment Can refuses but also allows is returned whole too. A nil
// also is ViewFor. also is asked only for a non-disabled actor of the
// appointment's tenant.
func ViewForWith(actor authz.Actor, appts []scheduling.Appointment, also func(scheduling.Appointment) bool) (full []scheduling.Appointment, busy []BusyBlock) {
	for _, appt := range appts {
		if Can(actor, View, appt) || (also != nil && !actor.Disabled && actor.TenantID != "" &&
			actor.TenantID == appt.TenantID && also(appt)) {
			full = append(full, appt)
			continue
		}
		if actor.Disabled || actor.Role != authz.RoleClinician {
			continue
		}
		if actor.TenantID == "" || actor.TenantID != appt.TenantID {
			continue
		}
		if appt.Status == scheduling.Cancelled || appt.Status == scheduling.LateCancelled {
			continue
		}
		busy = append(busy, BusyBlock{
			StaffID: appt.StaffID,
			Start:   appt.Start,
			End:     appt.End,
		})
	}
	return full, busy
}

// SuiteRole reports whether r is one of the suites' staff roles (an
// instructor, technician, attendant or trainer): a module role that is not a
// property role. Like a clinician, it may act only on the appointments
// whose StaffID is its own; unlike one, it sees no busy blocks.
func SuiteRole(r authz.Role) bool {
	return authz.ModuleRole(r) && !authz.PropertyRole(r)
}
