// Package classes is group sessions with a roster, a neutral base module
// (v3 report, 2026-12-07; Nicky's go of the same day): a class (a title,
// a place, its instructors, its capacity), its dated sessions, and a seat
// for each attendee, booked or on the waitlist, then marked attended or
// missed.
//
// Scheduling keeps one-to-one appointments; a class is a group with
// seats. An attendee is a customer, named by id. A seat may be taken on an
// attendee's behalf by another customer, a guardian (the swim school's
// ask, 2026-12-07): whether a customer acts for another is a hook core
// wires (customers' delegate link when it lands, or the swim module's
// guardian list). A class may carry a level reference, and a booking
// checks the attendee against it through another hook. The cap of a
// session is the class's capacity, and, when the class sets a number per
// instructor, no more than that many for each instructor it has.
//
// Nothing is deleted: a session is cancelled, a seat cancelled; a freed
// seat goes to the first on the waitlist.
package classes

import (
	"time"

	"newmill-platform/internal/phiguard"
)

// The module's name and the key of the service it provides.
const (
	ModuleName  = "classes"
	ServiceName = "classes" // *Service
)

// Client codes this module adds: a stale version or a state that does
// not allow the change; an attendee who does not meet the class's level.
// Both HTTP 409.
const (
	CodeConflict    phiguard.Code = "conflict"
	CodeNotEligible phiguard.Code = "not_eligible"
)

var (
	ErrForbidden   error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound    error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid     error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal    error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict    error = &phiguard.ClientError{Code: CodeConflict}
	ErrNotEligible error = &phiguard.ClientError{Code: CodeNotEligible}
)

// Session statuses.
const (
	SessionScheduled = "scheduled"
	SessionCancelled = "cancelled"
)

// Seat statuses.
const (
	SeatBooked    = "booked"
	SeatWaiting   = "waitlisted"
	SeatCancelled = "cancelled"
	SeatAttended  = "attended"
	SeatMissed    = "no_show"
)

// Limits.
const (
	MaxTitleLen     = 120
	MaxLocationLen  = 120
	MaxStaff        = 4
	MaxCapacity     = 500
	MaxPerStaff     = 100
	MaxMinutes      = 600
	MaxWeeks        = 52
	MaxRangeDays    = 62
	MaxSessionsList = 1000
)

// Class is a group activity that meets in sessions.
type Class struct {
	ID       string   `json:"id"`
	TenantID string   `json:"-"`
	Title    string   `json:"title"`
	Location string   `json:"location"`
	StaffIDs []string `json:"staff_ids"` // instructors, users of the business
	Capacity int      `json:"capacity"`
	// PerStaff caps a session at this many attendees for each instructor
	// (a swimmer-to-instructor ratio); 0 is no such cap.
	PerStaff int `json:"per_staff"`
	// LevelRef names a level kept by another module (a swim level, say);
	// a booking checks the attendee against it. Empty is any attendee.
	LevelRef  string    `json:"level_ref,omitempty"`
	Active    bool      `json:"active"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Cap is how many seats a session of the class has.
func (c Class) Cap() int {
	n := c.Capacity
	if c.PerStaff > 0 && len(c.StaffIDs) > 0 && c.PerStaff*len(c.StaffIDs) < n {
		n = c.PerStaff * len(c.StaffIDs)
	}
	return n
}

// Session is one meeting of a class.
type Session struct {
	ID       string    `json:"id"`
	TenantID string    `json:"-"`
	ClassID  string    `json:"class_id"`
	StartsAt time.Time `json:"starts_at"`
	Minutes  int       `json:"minutes"`
	Status   string    `json:"status"`
	Version  int       `json:"version"`
	Booked   int       `json:"booked"`  // read only: seats booked, attended or missed
	Waiting  int       `json:"waiting"` // read only: seats on the waitlist
}

// Seat is one attendee's place in a session.
type Seat struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"-"`
	SessionID   string    `json:"session_id"`
	ClassID     string    `json:"class_id"`
	AttendeeRef string    `json:"attendee_id"`
	GuardianRef string    `json:"guardian_id,omitempty"` // the customer who took it for the attendee
	BookedBy    string    `json:"booked_by,omitempty"`   // the staff member who took it
	Status      string    `json:"status"`
	MarkedBy    string    `json:"marked_by,omitempty"`
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Holds reports whether a seat holds a place or a place in line: any
// status but cancelled.
func (s Seat) Holds() bool { return s.Status != SeatCancelled }

// Taken reports whether a seat counts against the cap.
func (s Seat) Taken() bool {
	return s.Status == SeatBooked || s.Status == SeatAttended || s.Status == SeatMissed
}
