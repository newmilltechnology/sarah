package payments

import (
	"context"
	"time"

	"newmill-platform/internal/modules/scheduling"
)

// PriceLookup gives the price of a session. The clinic's fee schedule belongs
// to the Good Faith Estimates module; the wiring fills this from its API, so
// this module never reads that module's tables.
type PriceLookup interface {
	// SessionPrice returns the self-pay price of an appointment type, and
	// false when the clinic has no price for it.
	SessionPrice(ctx context.Context, tenantID, appointmentTypeID string) (Money, bool, error)
}

// AppointmentOutcome is what this module needs to know when an appointment
// ends one way or another. It carries ids only.
type AppointmentOutcome struct {
	TenantID      string
	AppointmentID string
	ClientRef     string
	TypeID        string
	Status        scheduling.Status
	At            time.Time
	Synthetic     bool
}

// FeeFor says what a client owes for an appointment outcome, if anything:
//
//   - attended, when the clinic charges attended sessions: the session price
//     of the appointment type; nothing when the clinic has no price for it;
//   - late cancelled: the late cancellation fee;
//   - no-show: the no-show fee;
//   - anything else, or payments off, or a fee of zero: nothing.
//
// The prices are looked up only when a session charge is due. FeeFor never
// charges a card; it only says what is owed. The charge's ID is left for the
// store to set.
func FeeFor(ctx context.Context, s Config, prices PriceLookup, o AppointmentOutcome) (Charge, bool, error) {
	if !s.Enabled {
		return Charge{}, false, nil
	}
	var kind ChargeKind
	var amount Money
	switch o.Status {
	case scheduling.Attended:
		if !s.ChargeAttended {
			return Charge{}, false, nil
		}
		price, ok, err := prices.SessionPrice(ctx, o.TenantID, o.TypeID)
		if err != nil {
			return Charge{}, false, err
		}
		if !ok {
			return Charge{}, false, nil
		}
		kind, amount = SessionFee, price
	case scheduling.LateCancelled:
		kind, amount = LateCancelFee, s.LateCancelFee
	case scheduling.NoShow:
		kind, amount = NoShowFee, s.NoShowFee
	default:
		return Charge{}, false, nil
	}
	if amount.Cents <= 0 {
		return Charge{}, false, nil
	}
	return Charge{
		TenantID:       o.TenantID,
		ClientRef:      o.ClientRef,
		AppointmentRef: o.AppointmentID,
		Kind:           kind,
		Amount:         amount,
		Synthetic:      o.Synthetic,
		CreatedAt:      o.At,
	}, true, nil
}
