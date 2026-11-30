package mileage

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
)

// TripRow is a trip as stored: from and to are sealed together as JSON.
type TripRow struct {
	ID, TenantID, UserID, Date string
	Tenths                     int
	Sealed                     []byte
	Purpose, RefType, RefID    string
	Status                     string
	Version                    int
	CreatedBy                  string
	CreatedAt, UpdatedAt       time.Time
	PaidBy                     string
	PaidAt                     *time.Time
	PaidTenths, PaidRate       int
}

// Paid is one trip's frozen claim when it is marked paid.
type Paid struct {
	TripID string
	Tenths int
	Rate   int
}

// Store keeps trips. Every write saves its audit event with it, in one
// transaction. Nothing is deleted.
type Store interface {
	InsertTrip(ctx context.Context, r TripRow, e audit.Event) error
	// UpdateTrip saves date, distance, sealed text, purpose, ref, status
	// and version when the stored trip is submitted at version r.Version-1;
	// otherwise ErrConflict.
	UpdateTrip(ctx context.Context, r TripRow, e audit.Event) error
	GetTrip(ctx context.Context, tenantID, id string) (TripRow, error)
	// Trips are those dated from..to inclusive, oldest date first, then by
	// creation; userID "" means everyone's.
	Trips(ctx context.Context, tenantID, userID, from, to string) ([]TripRow, error)
	// MarkPaid marks every listed trip paid, all or none: ErrConflict when
	// any is not submitted.
	MarkPaid(ctx context.Context, tenantID string, paid []Paid, by string, at time.Time, e audit.Event) error
}
