package portal

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Limits on a booking request.
const (
	MaxRequesterNameRunes    = 200
	MaxRequesterContactRunes = 320
	MaxBookingLength         = 8 * time.Hour
)

// BookingRequest is a requester's ask for one slot with one staff member. It
// is a request, not a booking: staff confirm it, which books the appointment
// through Scheduling, or decline it. StaffID is the staff member the slot is
// with. RequesterName and RequesterContact are stored sealed and never
// printed or logged.
type BookingRequest struct {
	ID                string
	TenantID          string
	StaffID           string
	AppointmentTypeID string
	Start             time.Time
	End               time.Time
	RequesterName     string `json:"-"`
	RequesterContact  string `json:"-"`
	Status            string
	CreatedAt         time.Time
	DecidedBy         string
	DecidedAt         *time.Time
	// AppointmentID is the appointment a confirmation booked; empty unless
	// confirmed.
	AppointmentID string
	Synthetic     bool
}

// String shows ids only.
func (b BookingRequest) String() string {
	return fmt.Sprintf("BookingRequest{ID:%s, TenantID:%s}", b.ID, b.TenantID)
}

// GoString shows ids only.
func (b BookingRequest) GoString() string {
	return fmt.Sprintf("portal.BookingRequest{ID:%q, TenantID:%q}", b.ID, b.TenantID)
}

// LogValue shows ids only.
func (b BookingRequest) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", b.ID), slog.String("tenant_id", b.TenantID))
}

// CheckBookingRequest refuses a bad new request and returns it with its text
// trimmed and its times in UTC whole microseconds. A new request is pending
// and undecided.
func CheckBookingRequest(b BookingRequest) (BookingRequest, error) {
	for _, id := range []string{b.ID, b.TenantID, b.StaffID, b.AppointmentTypeID} {
		if !ids.IsUUID(id) {
			return BookingRequest{}, ErrInvalid
		}
	}
	if b.Status != StatusPending || b.DecidedBy != "" || b.DecidedAt != nil || b.AppointmentID != "" {
		return BookingRequest{}, ErrInvalid
	}
	if b.Start.IsZero() || !b.End.After(b.Start) || b.End.Sub(b.Start) > MaxBookingLength || b.CreatedAt.IsZero() {
		return BookingRequest{}, ErrInvalid
	}
	b.RequesterName = strings.TrimSpace(b.RequesterName)
	b.RequesterContact = strings.TrimSpace(b.RequesterContact)
	if !okText(b.RequesterName, MaxRequesterNameRunes) || !okText(b.RequesterContact, MaxRequesterContactRunes) {
		return BookingRequest{}, ErrInvalid
	}
	b.Start, b.End, b.CreatedAt = micro(b.Start), micro(b.End), micro(b.CreatedAt)
	return b, nil
}

// CanDecide reports whether a request may move from status from to status
// to: pending to confirmed or declined, nothing else.
func CanDecide(from, to string) bool {
	return from == StatusPending && (to == StatusConfirmed || to == StatusDeclined)
}

// Opening is one free slot a business offers on its public booking page:
// free and busy time only (P0), with the staff member's and the appointment
// type's display names, which are the business's configuration, not
// customer data.
type Opening struct {
	StaffID   string
	StaffName string
	TypeID    string
	TypeName  string
	Start     time.Time
	End       time.Time
	// Location is the staff member's time zone, for showing the time.
	Location *time.Location
}

// Openings lists a business's free slots, so this package never reaches into
// the Scheduling module.
type Openings interface {
	// Openings returns the business's openings starting in [from, to), by
	// start.
	Openings(ctx context.Context, tenantID string, from, to time.Time) ([]Opening, error)
}

// Booker books and cancels appointments in the Scheduling module for a
// confirmed request, as the staff member confirming it, so the Scheduling
// service checks and audits the booking itself.
type Booker interface {
	// Book books an appointment apptID for customerID in the request's slot.
	// A slot no longer free is ErrConflict; a customer or slot the actor may
	// not book is ErrBadRequest.
	Book(ctx context.Context, a authz.Actor, r BookingRequest, customerID, apptID string) error
	// Cancel cancels the appointment apptID, undoing Book.
	Cancel(ctx context.Context, a authz.Actor, apptID string) error
}

// checkDecision checks a decision's appointment id: a uuid for a
// confirmation, empty for a decline.
func checkDecision(status, appointmentID string) bool {
	if status == StatusConfirmed {
		return ids.IsUUID(appointmentID)
	}
	return appointmentID == ""
}

// CheckDecision is checkDecision for stores.
func CheckDecision(status, appointmentID string) bool { return checkDecision(status, appointmentID) }

// okText reports s non-empty, valid UTF-8, at most max runes and free of
// control characters.
func okText(s string, max int) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
