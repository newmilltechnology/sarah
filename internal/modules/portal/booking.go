package portal

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"newmill-platform/internal/ids"
)

// Limits on a booking request.
const (
	MaxRequesterNameRunes    = 200
	MaxRequesterContactRunes = 320
	MaxBookingLength         = 8 * time.Hour
)

// BookingRequest is a requester's ask for one slot with one clinician. It is
// a request, not a booking: staff confirm or decline it, and booking through
// Scheduling comes later. RequesterName and RequesterContact are stored
// sealed and never printed or logged.
type BookingRequest struct {
	ID                string
	TenantID          string
	ClinicianID       string
	AppointmentTypeID string
	Start             time.Time
	End               time.Time
	RequesterName     string `json:"-"`
	RequesterContact  string `json:"-"`
	Status            string
	CreatedAt         time.Time
	DecidedBy         string
	DecidedAt         *time.Time
	Synthetic         bool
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
	for _, id := range []string{b.ID, b.TenantID, b.ClinicianID, b.AppointmentTypeID} {
		if !ids.IsUUID(id) {
			return BookingRequest{}, ErrInvalid
		}
	}
	if b.Status != StatusPending || b.DecidedBy != "" || b.DecidedAt != nil {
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
