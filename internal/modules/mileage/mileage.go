// Package mileage is the mileage module, a neutral base module (design v1,
// Nicky 2026-11-30): staff log the trips they drive for work, the first
// stretch of each workday's driving is taken off as the normal commute, and
// an administrator sees each pay period's claim per person, marks it paid,
// and downloads it as a file (CSV).
//
// A trip's distance is kept in tenths of a kilometre or mile (the business
// picks the unit) and money in thousandths of the currency; no currency is
// named. A trip's from and to can name a home, so they are stored sealed
// with the field key (internal/fieldcrypt). It connects to no payroll or
// accounting service.
package mileage

import (
	"time"

	"newmill-platform/internal/phiguard"
)

// The module's name and the key of the service it provides.
const (
	ModuleName  = "mileage"
	ServiceName = "mileage" // *Service
)

// CodeConflict is a trip that is paid or voided and cannot change, or a
// stale version. HTTP answers 409.
const CodeConflict phiguard.Code = "conflict"

var (
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict  error = &phiguard.ClientError{Code: CodeConflict}
)

// Trip statuses. Nothing is deleted: a trip entered by mistake is voided.
const (
	StatusSubmitted = "submitted"
	StatusPaid      = "paid"
	StatusVoided    = "voided"
)

// Purposes is what a trip may be for, in the order offered.
var Purposes = []string{"Travel to a work site", "Return home from a work site", "Supplier run", "Between work sites",
	"Picking up or dropping off materials or equipment", "Out-of-town travel", "Other business"}

// Limits.
const (
	MaxPlace     = 200
	MaxTenths    = 20000 // 2000 km or miles in one trip
	MaxListLimit = 1000
)

// Trip is one drive for work.
type Trip struct {
	ID       string `json:"id"`
	TenantID string `json:"-"`
	UserID   string `json:"user_id"`
	Date     string `json:"date"` // YYYY-MM-DD
	// Tenths is the distance driven, in tenths of the business's unit.
	Tenths  int    `json:"tenths"`
	From    string `json:"from"` // sealed
	To      string `json:"to"`   // sealed
	Purpose string `json:"purpose"`
	// RefType and RefID point at a record of another module, such as a
	// work site, by its documents owner type; both empty for none.
	RefType   string     `json:"ref_type,omitempty"`
	RefID     string     `json:"ref_id,omitempty"`
	Status    string     `json:"status"`
	Version   int        `json:"version"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	PaidBy    string     `json:"paid_by,omitempty"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
	// PaidTenths and PaidRate are the claim and the rate as paid, frozen
	// when the trip is marked paid.
	PaidTenths int `json:"paid_tenths,omitempty"`
	PaidRate   int `json:"paid_rate,omitempty"`
}

// Claim is a trip's distance split into the commute taken off and the
// distance claimed, in tenths.
type Claim struct {
	TripID  string `json:"trip_id"`
	Commute int    `json:"commute_tenths"`
	Claim   int    `json:"claim_tenths"`
	// Amount is in thousandths of the currency: Claim times the rate.
	Amount int `json:"amount_thousandths"`
}

// PersonSummary is one person's trips in a pay period.
type PersonSummary struct {
	UserID  string  `json:"user_id"`
	Name    string  `json:"name"`
	Trips   int     `json:"trips"`
	Driven  int     `json:"driven_tenths"`
	Commute int     `json:"commute_tenths"`
	Claim   int     `json:"claim_tenths"`
	Amount  int     `json:"amount_thousandths"`
	Paid    bool    `json:"paid"`
	Claims  []Claim `json:"claims"`
}

// Period is a pay period, Start to End inclusive, as YYYY-MM-DD.
type Period struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// PeriodView is a pay period's trips for one person, with their claims.
type PeriodView struct {
	Period Period  `json:"period"`
	Unit   string  `json:"unit"`
	Rate   int     `json:"rate_thousandths"`
	Trips  []Trip  `json:"trips"`
	Claims []Claim `json:"claims"`
}
