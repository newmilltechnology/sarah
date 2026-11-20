package property

import (
	"errors"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
)

// LeaseStatus is where a lease is in its life.
type LeaseStatus string

// The statuses of a lease.
const (
	Draft  LeaseStatus = "draft"
	Active LeaseStatus = "active"
	Ended  LeaseStatus = "ended"
)

func (s LeaseStatus) valid() bool { return s == Draft || s == Active || s == Ended }

// ErrInvalidLeaseTransition is the single error LeaseTransition returns.
var ErrInvalidLeaseTransition = errors.New("property: invalid lease status transition")

// LeaseTransition allows draft -> active, draft -> ended (a draft dropped)
// and active -> ended. Ended is final.
func LeaseTransition(from, to LeaseStatus) error {
	switch {
	case from == Draft && (to == Active || to == Ended):
		return nil
	case from == Active && to == Ended:
		return nil
	}
	return ErrInvalidLeaseTransition
}

// MaxResidentsPerLease is the most residents one lease names.
const MaxResidentsPerLease = 8

// Lease lets one unit to one or more residents. P1. Start and End are
// calendar dates (midnight UTC); End is nil for month to month. Rent is due
// each month on DueDay.
type Lease struct {
	ID          string   // uuid
	TenantID    string   // uuid
	UnitID      string   // uuid
	ResidentIDs []string // uuids, at least one, no repeats
	Start       time.Time
	End         *time.Time
	Rent        payments.Money // monthly
	Deposit     payments.Money
	DueDay      int // 1 to 28
	Status      LeaseStatus
	EndedOn     *time.Time // the date it ended, set with Ended
	Synthetic   bool
	CreatedAt   time.Time
}

// Validate checks l. Its error names the field, never its value.
func (l Lease) Validate() error {
	switch {
	case !ids.IsUUID(l.ID):
		return fieldErr("id")
	case !ids.IsUUID(l.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(l.UnitID):
		return fieldErr("unit_id")
	case len(l.ResidentIDs) == 0 || len(l.ResidentIDs) > MaxResidentsPerLease:
		return fieldErr("resident_ids")
	}
	seen := map[string]bool{}
	for _, r := range l.ResidentIDs {
		if !ids.IsUUID(r) || seen[r] {
			return fieldErr("resident_ids")
		}
		seen[r] = true
	}
	switch {
	case !isDate(l.Start):
		return fieldErr("start")
	case l.End != nil && (!isDate(*l.End) || !l.End.After(l.Start)):
		return fieldErr("end")
	case l.Rent.Currency != payments.USD || l.Rent.Cents <= 0 || l.Rent.Cents > MaxRentCents:
		return fieldErr("rent")
	case l.Deposit.Currency != payments.USD || l.Deposit.Cents < 0 || l.Deposit.Cents > MaxRentCents:
		return fieldErr("deposit")
	case l.DueDay < 1 || l.DueDay > 28:
		return fieldErr("due_day")
	case !l.Status.valid():
		return fieldErr("status")
	case (l.Status == Ended) != (l.EndedOn != nil):
		return fieldErr("ended_on")
	case l.EndedOn != nil && !isDate(*l.EndedOn):
		return fieldErr("ended_on")
	case !l.Synthetic:
		return fieldErr("synthetic")
	case l.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// HasResident reports whether the lease names residentID.
func (l Lease) HasResident(residentID string) bool {
	for _, r := range l.ResidentIDs {
		if r == residentID {
			return true
		}
	}
	return false
}
