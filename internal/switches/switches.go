// Package switches holds the per-tenant security switches.
//
// There are seven switches: mfa, idle_logoff, audit_reads, min_necessary,
// break_glass_review, retention, notification_content. Each has a Level,
// Full or Lower, and every switch defaults to Full.
//
// A switch cannot be lowered on a tenant flagged as HIPAA covered: Change
// refuses it and returns a Decision carrying the audit action the caller
// should record. This package does not write audit records itself and does
// not touch a database.
package switches

import "strconv"

// Switch names. These are the names accepted by Change and the JSON keys of
// a Set.
const (
	SwitchMFA                 = "mfa"
	SwitchIdleLogoff          = "idle_logoff"
	SwitchAuditReads          = "audit_reads"
	SwitchMinNecessary        = "min_necessary"
	SwitchBreakGlassReview    = "break_glass_review"
	SwitchRetention           = "retention"
	SwitchNotificationContent = "notification_content"
)

// switchNames lists the seven switches in a fixed order.
var switchNames = [...]string{
	SwitchMFA,
	SwitchIdleLogoff,
	SwitchAuditReads,
	SwitchMinNecessary,
	SwitchBreakGlassReview,
	SwitchRetention,
	SwitchNotificationContent,
}

// SwitchNames returns the seven switch names in a fixed order.
func SwitchNames() []string {
	names := make([]string, len(switchNames))
	copy(names, switchNames[:])
	return names
}

// Level is the level of a switch: Full or Lower. Full is the zero value, so
// a freshly built Set has every switch at Full.
type Level int

const (
	// Full is the default level of every switch.
	Full Level = iota
	// Lower is the reduced level. Lowering a switch on a HIPAA covered
	// tenant is refused.
	Lower
)

// String returns "full" or "lower".
func (l Level) String() string {
	switch l {
	case Full:
		return "full"
	case Lower:
		return "lower"
	default:
		return "level(" + strconv.Itoa(int(l)) + ")"
	}
}

func (l Level) valid() bool {
	return l == Full || l == Lower
}

// Set holds the level of each of the seven switches. The zero value has
// every switch at Full.
type Set struct {
	MFA                 Level `json:"mfa"`
	IdleLogoff          Level `json:"idle_logoff"`
	AuditReads          Level `json:"audit_reads"`
	MinNecessary        Level `json:"min_necessary"`
	BreakGlassReview    Level `json:"break_glass_review"`
	Retention           Level `json:"retention"`
	NotificationContent Level `json:"notification_content"`
}

// Defaults returns a Set with every switch at Full.
func Defaults() Set {
	return Set{}
}

// set returns a copy of s with the named switch at level. It reports false
// if the name is not one of the seven switches.
func (s Set) set(name string, level Level) (Set, bool) {
	switch name {
	case SwitchMFA:
		s.MFA = level
	case SwitchIdleLogoff:
		s.IdleLogoff = level
	case SwitchAuditReads:
		s.AuditReads = level
	case SwitchMinNecessary:
		s.MinNecessary = level
	case SwitchBreakGlassReview:
		s.BreakGlassReview = level
	case SwitchRetention:
		s.Retention = level
	case SwitchNotificationContent:
		s.NotificationContent = level
	default:
		return s, false
	}
	return s, true
}

// level returns the level of the named switch. It reports false if the name
// is not one of the seven switches.
func (s Set) level(name string) (Level, bool) {
	switch name {
	case SwitchMFA:
		return s.MFA, true
	case SwitchIdleLogoff:
		return s.IdleLogoff, true
	case SwitchAuditReads:
		return s.AuditReads, true
	case SwitchMinNecessary:
		return s.MinNecessary, true
	case SwitchBreakGlassReview:
		return s.BreakGlassReview, true
	case SwitchRetention:
		return s.Retention, true
	case SwitchNotificationContent:
		return s.NotificationContent, true
	default:
		return Full, false
	}
}

// Tenant is a customer tenant with its HIPAA flag and its switch set.
type Tenant struct {
	ID           string
	HIPAACovered bool
	Switches     Set
}

// Reason is a short code explaining a Decision.
type Reason string

const (
	ReasonOK                       Reason = "ok"
	ReasonNoChange                 Reason = "no_change"
	ReasonUnknownSwitch            Reason = "unknown_switch"
	ReasonInvalidLevel             Reason = "invalid_level"
	ReasonLowerRefusedOnCovered    Reason = "lower_refused_on_covered"
	ReasonHIPAACoveredLowerRefused Reason = "hipaa_covered_lower_refused"
)

// Audit actions carried on a Decision. This package does not write audit
// records; the caller records Decision.AuditAction.
const (
	AuditSwitchLowerRefused       = "switch.lower.refused"
	AuditSwitchLower              = "switch.lower"
	AuditSwitchRaise              = "switch.raise"
	AuditSwitchUnknownRefused     = "switch.unknown.refused"
	AuditHIPAACoveredLowerRefused = "hipaa_covered.lower.refused"
)

// Decision says whether a change was allowed, why, and what the caller
// should audit.
type Decision struct {
	Allowed     bool
	Reason      Reason
	AuditAction string
}

// Change returns a copy of t with the named switch moved to level, plus the
// Decision for it. Lowering a switch on a HIPAA covered tenant is refused;
// raising is allowed. On a non-covered tenant both directions are allowed.
// An unknown switch name or an invalid level is refused. A request to set a
// switch to Lower counts as a lowering even if the switch is already Lower.
// t itself is never modified.
func Change(t Tenant, name string, level Level) (Tenant, Decision) {
	if !level.valid() {
		return t, Decision{Allowed: false, Reason: ReasonInvalidLevel, AuditAction: AuditSwitchUnknownRefused}
	}
	if _, ok := t.Switches.level(name); !ok {
		return t, Decision{Allowed: false, Reason: ReasonUnknownSwitch, AuditAction: AuditSwitchUnknownRefused}
	}
	if level == Lower {
		if t.HIPAACovered {
			return t, Decision{Allowed: false, Reason: ReasonLowerRefusedOnCovered, AuditAction: AuditSwitchLowerRefused}
		}
		out := t
		out.Switches, _ = t.Switches.set(name, Lower)
		return out, Decision{Allowed: true, Reason: ReasonOK, AuditAction: AuditSwitchLower}
	}
	out := t
	out.Switches, _ = t.Switches.set(name, Full)
	return out, Decision{Allowed: true, Reason: ReasonOK, AuditAction: AuditSwitchRaise}
}

// SetHIPAACovered returns a copy of t with HIPAACovered set to covered.
// Dropping HIPAA coverage is refused in this version; adding it is allowed.
// A request that changes nothing is allowed with ReasonNoChange and an empty
// AuditAction, because there is nothing to audit.
func SetHIPAACovered(t Tenant, covered bool) (Tenant, Decision) {
	switch {
	case t.HIPAACovered == covered:
		return t, Decision{Allowed: true, Reason: ReasonNoChange}
	case covered:
		return Tenant{ID: t.ID, HIPAACovered: true, Switches: t.Switches},
			Decision{Allowed: true, Reason: ReasonOK, AuditAction: AuditSwitchRaise}
	default:
		return t, Decision{Allowed: false, Reason: ReasonHIPAACoveredLowerRefused, AuditAction: AuditHIPAACoveredLowerRefused}
	}
}
