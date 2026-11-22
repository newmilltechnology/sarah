package payments

import (
	"context"
	"time"
)

// PriceLookup gives the price of a booking. The price list belongs to
// another module (a clinic's fee schedule, say); the wiring fills this from
// its API, so this module never reads that module's tables.
type PriceLookup interface {
	// BookingPrice returns the price of a bookable type, and false when the
	// business has no price for it.
	BookingPrice(ctx context.Context, tenantID, bookingTypeID string) (Money, bool, error)
}

// BookingStatus is how a booking ended, as far as fees go. The values are
// the scheduling module's own words, so the wiring passes them through.
type BookingStatus string

// The booking outcomes that can carry a fee, and a timely cancellation,
// which never does.
const (
	Attended      BookingStatus = "attended"
	LateCancelled BookingStatus = "late_cancelled"
	NoShow        BookingStatus = "no_show"
	Cancelled     BookingStatus = "cancelled"
)

// BookingOutcome is what this module needs to know when a booking ends one
// way or another. It carries ids only. AccountRef may be empty.
type BookingOutcome struct {
	TenantID    string
	BookingID   string
	CustomerRef string
	AccountRef  string
	TypeID      string
	Status      BookingStatus
	At          time.Time
	Synthetic   bool
}

// FeeFor says what is owed for a booking outcome, if anything:
//
//   - attended, when the business charges attended bookings: the price of
//     the bookable type; nothing when it has no price for it;
//   - late cancelled: the late cancellation fee;
//   - no-show: the no-show fee;
//   - anything else, or payments off, or a fee of zero: nothing.
//
// The price is looked up only when a booking fee is due. FeeFor never
// charges a card; it only says what is owed. The charge's ID is left for the
// store to set.
func FeeFor(ctx context.Context, s Config, prices PriceLookup, o BookingOutcome) (Charge, bool, error) {
	if !s.Enabled {
		return Charge{}, false, nil
	}
	var kind ChargeKind
	var amount Money
	switch o.Status {
	case Attended:
		if !s.ChargeAttended {
			return Charge{}, false, nil
		}
		price, ok, err := prices.BookingPrice(ctx, o.TenantID, o.TypeID)
		if err != nil {
			return Charge{}, false, err
		}
		if !ok {
			return Charge{}, false, nil
		}
		kind, amount = BookingFee, price
	case LateCancelled:
		kind, amount = LateCancelFee, s.LateCancelFee
	case NoShow:
		kind, amount = NoShowFee, s.NoShowFee
	default:
		return Charge{}, false, nil
	}
	if amount.Cents <= 0 {
		return Charge{}, false, nil
	}
	return Charge{
		TenantID:    o.TenantID,
		CustomerRef: o.CustomerRef,
		AccountRef:  o.AccountRef,
		BookingRef:  o.BookingID,
		Kind:        kind,
		Amount:      amount,
		Synthetic:   o.Synthetic,
		CreatedAt:   o.At,
	}, true, nil
}
