package stafftime

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
)

// Store keeps punches, edits, timesheets, payroll refs and export records.
// Every write saves its audit event with it, in one transaction. Methods
// return ErrNotFound, ErrConflict or another error; nothing is deleted.
type Store interface {
	// OpenPunch is the user's open punch, or nil.
	OpenPunch(ctx context.Context, tenantID, userID string) (*Punch, error)
	GetPunch(ctx context.Context, tenantID, id string) (Punch, error)
	// Punches are those with clock_in in [from, to), oldest first; userID
	// "" means every user's.
	Punches(ctx context.Context, tenantID, userID string, from, to time.Time) ([]Punch, error)
	// InsertPunch returns ErrConflict when p is open and the user already
	// has an open punch.
	InsertPunch(ctx context.Context, p Punch, e audit.Event) error
	// ClosePunch sets the clock-out of an open punch, and its note when
	// note is not empty; ErrConflict when the punch is not open.
	ClosePunch(ctx context.Context, tenantID, id string, out time.Time, note string, e audit.Event) error
	// EditPunch saves ed.NewIn and ed.NewOut on the punch and keeps ed.
	EditPunch(ctx context.Context, ed Edit, e audit.Event) error

	// Sheet is the saved timesheet row; ok is false when there is none.
	Sheet(ctx context.Context, tenantID, userID, periodStart string) (row SheetRow, ok bool, err error)
	Sheets(ctx context.Context, tenantID, periodStart string) ([]SheetRow, error)
	PutSheet(ctx context.Context, r SheetRow, e audit.Event) error

	// People maps user ids to payroll refs.
	People(ctx context.Context, tenantID string) (map[string]string, error)
	// PutPerson sets a user's payroll ref; "" clears it.
	PutPerson(ctx context.Context, tenantID, userID, ref string, e audit.Event) error

	InsertExport(ctx context.Context, x Export, e audit.Event) error
	GetExport(ctx context.Context, tenantID, id string) (Export, error)
}
