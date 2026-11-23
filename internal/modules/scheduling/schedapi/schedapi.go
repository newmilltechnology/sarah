// Package schedapi is what the scheduling base module publishes to the
// modules after it (plan v2, step 4; API v2 approved by core 2026-11-22).
//
// Scheduling is neutral: staff members, bookable types, schedules and
// appointments for a customer. Other modules read its services through
// module.Get under the names below, as these interfaces, so they need not
// import schedsvc or catalogpg. An industry layer (the clinical module)
// gives scheduling its own words, adds links to an appointment and adds
// access rules through the Layer published as ServiceLayer, in its own
// Data hook; scheduling freezes the Layer in its Jobs hook.
//
// This package holds no state but the Layer, and no database or network.
package schedapi

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
)

// The names scheduling publishes its services under.
const (
	ServiceAppointments  = "scheduling.appointments"   // Appointments (*schedsvc.Service)
	ServiceBookableTypes = "scheduling.bookable_types" // BookableTypes (*catalogpg.Store)
	ServiceStaff         = "scheduling.staff"          // Staff (*catalogpg.Store)
	ServiceLayer         = "scheduling.layer"          // *Layer
)

// Appointments is the appointment service. Every call checks policy inside
// the service: a missing appointment and a refused one give the same
// not-found error. A system job's read takes an authz.SystemJob, never an
// actor.
type Appointments interface {
	// List returns the appointments overlapping [from, to) the actor may
	// see in full, for one staff member or, with an empty staffID, every
	// one, and busy blocks for the rest a staff member may not see.
	List(ctx context.Context, actor authz.Actor, staffID string, from, to time.Time) ([]scheduling.Appointment, []access.BusyBlock, error)
	Book(ctx context.Context, actor authz.Actor, appt scheduling.Appointment) (scheduling.Appointment, error)
	Move(ctx context.Context, actor authz.Actor, apptID string, newStart, newEnd time.Time) (scheduling.Appointment, error)
	Cancel(ctx context.Context, actor authz.Actor, apptID string) (scheduling.Appointment, error)
	MarkAttendance(ctx context.Context, actor authz.Actor, apptID string, attended bool) (scheduling.Appointment, error)
	// Upcoming is a system job's read (the reminder run): booked and
	// confirmed appointments starting in [from, to), with each staff
	// member's time zone from zones.
	Upcoming(ctx context.Context, job authz.SystemJob, tenantID string, from, to time.Time, zones Zones) ([]UpcomingAppt, error)
}

// Zones gives a staff member's schedule, for its time zone.
type Zones interface {
	ScheduleFor(ctx context.Context, tenantID, staffID string) (scheduling.Schedule, bool, error)
}

// UpcomingAppt is one appointment a system job may act on: ids, start,
// status and the staff member's time zone. No customer detail.
type UpcomingAppt struct {
	ID          string
	CustomerRef string
	StaffID     string
	Start       time.Time
	Status      scheduling.Status
	TimeZone    string // IANA; "UTC" when the staff member has no schedule
}

// Staff is staff members' schedules.
type Staff interface {
	Zones
	PutSchedule(ctx context.Context, sched scheduling.Schedule) error
}

// BookableTypes is the kinds of appointment a tenant offers.
type BookableTypes interface {
	BookableTypes(ctx context.Context, tenantID string) ([]scheduling.BookableType, error)
	AddBookableType(ctx context.Context, typ scheduling.BookableType) error
}
