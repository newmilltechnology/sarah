package claims

import "time"

// This file holds the claims module's own service-line value type.
//
// The Good Faith Estimates module (branch module/gfe) will own a shared
// service-line value-types package and the fee schedule. Until that package is
// on main, ServiceLine lives here, alone in this file, so it can be swapped for
// the shared type later without touching the rest of the module. Nothing in
// this module imports module/gfe code.

// MaxModifiers is the most procedure modifiers one service line carries.
const MaxModifiers = 4

// MaxPointers is the most diagnosis pointers one service line carries.
const MaxPointers = 4

// ServiceLine is one billed service on a claim.
//
// ServiceDate is a calendar date: UTC midnight, no time of day. Code is a CPT
// or HCPCS Level II code. ChargeCents is the charge in integer cents, stored
// on the line when the claim is created and never recomputed from a fee
// schedule afterwards. PlaceOfService is the two-digit CMS place of service
// code. DiagPointers are 1-based indexes into the claim's Diagnoses, one to
// MaxPointers of them, the first being the primary.
type ServiceLine struct {
	ServiceDate    time.Time // date only, UTC midnight
	Code           string
	Modifiers      []string // 0 to MaxModifiers
	Units          int
	ChargeCents    int64
	PlaceOfService string
	DiagPointers   []int // 1-based, 1 to MaxPointers
}

// Clone returns a copy of l that shares no slice with it.
func (l ServiceLine) Clone() ServiceLine {
	if l.Modifiers != nil {
		l.Modifiers = append([]string(nil), l.Modifiers...)
	}
	if l.DiagPointers != nil {
		l.DiagPointers = append([]int(nil), l.DiagPointers...)
	}
	return l
}
