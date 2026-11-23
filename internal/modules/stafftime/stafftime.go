// Package stafftime is the staff time module, a neutral base module: staff
// clock in and out, timesheets per pay period, an administrator's approval,
// and a payroll export file (CSV) an administrator downloads.
//
// It holds hours only. No pay rate, wage, tax or identity number is ever
// stored, and the module connects to no payroll vendor or service: choosing
// one is a gate for Nicky. A punch is stamped by the server clock, never the
// client's, and belongs to the day and pay period of its clock-in, in the
// business time zone (the core's core.time_zone setting).
package stafftime

import (
	"time"

	"newmill-platform/internal/phiguard"
)

// The module's name and the key of the service it provides.
const (
	ModuleName  = "stafftime"
	ServiceTime = "stafftime.time" // *Service
)

// Client error codes this module adds to the core's. Each is a refusal of
// a request that is well formed but cannot be done in the record's present
// state; the HTTP layer answers 409 for all three.
const (
	CodeConflict phiguard.Code = "conflict"  // a punch is already open, or none is
	CodeLocked   phiguard.Code = "locked"    // the pay period is submitted or approved
	CodeNotReady phiguard.Code = "not_ready" // the period cannot be approved or exported yet
)

var (
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict  error = &phiguard.ClientError{Code: CodeConflict}
	ErrLocked    error = &phiguard.ClientError{Code: CodeLocked}
	ErrNotReady  error = &phiguard.ClientError{Code: CodeNotReady}
)

// Source of a punch: the staff member's own clock-in, or an administrator's
// entry for them.
const (
	SourceSelf  = "self"
	SourceAdmin = "admin"
)

// Status of a timesheet. A period with no saved timesheet is open.
type Status string

const (
	StatusOpen      Status = "open"
	StatusSubmitted Status = "submitted"
	StatusApproved  Status = "approved"
)

// Limits.
const (
	MaxNote         = 280
	MaxReason       = 280
	LongPunch       = 16 * time.Hour // a longer punch is flagged on the timesheet
	MaxPunch        = 7 * 24 * time.Hour
	MaxOvertimeWeek = 10080 // minutes in a week
)

// Flags shown on a timesheet.
const (
	FlagOpenPunch = "open_punch"
	FlagLongPunch = "long_punch"
	FlagEdited    = "edited"
)

// Punch is one stretch of work: a clock-in and, once closed, a clock-out.
type Punch struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"-"`
	UserID    string     `json:"user_id"`
	In        time.Time  `json:"clock_in"`
	Out       *time.Time `json:"clock_out"`
	Source    string     `json:"source"`
	Note      string     `json:"note,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	Edited    bool       `json:"edited"`
}

// Edit is an administrator's change to a punch. The old times are kept.
type Edit struct {
	ID       string
	TenantID string
	PunchID  string
	By       string
	At       time.Time
	Reason   string
	OldIn    time.Time
	OldOut   *time.Time
	NewIn    time.Time
	NewOut   time.Time
}

// SheetRow is a saved timesheet's state for one person and period.
type SheetRow struct {
	TenantID    string
	UserID      string
	PeriodStart string // YYYY-MM-DD
	PeriodEnd   string
	Status      Status
	SubmittedAt *time.Time
	ApprovedBy  string
	ApprovedAt  *time.Time
	// ReopenReason is the administrator's reason for the last reopen.
	ReopenReason string
}

// Export records one payroll export file. Its bytes are not stored: each
// download rebuilds the file from the approved timesheets.
type Export struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"-"`
	PeriodStart string    `json:"period_start"`
	PeriodEnd   string    `json:"period_end"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	Rows        int       `json:"rows"`
	SHA256      string    `json:"sha256"`
	ReexportOf  string    `json:"reexport_of,omitempty"`
}
