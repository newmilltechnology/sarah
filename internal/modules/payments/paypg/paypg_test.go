package paypg

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments/paysvc"
)

func TestNewNeedsPool(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrMissingPool) {
		t.Errorf("New(nil) err = %v", err)
	}
}

// A nil-pool Store would panic on any database call, so these show the ids
// are refused before the database.
func TestBadIDsRefusedBeforeDatabase(t *testing.T) {
	ctx := context.Background()
	s := &Store{}
	const good = "aaaaaaaa-6666-4666-8666-666666666666"
	for _, bad := range []string{"", "SYNTH", "AAAAAAAA-6666-4666-8666-666666666666"} {
		if _, err := s.GetCharge(ctx, good, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("GetCharge(%q) err = %v", bad, err)
		}
		if _, err := s.GetPayment(ctx, bad, good); !errors.Is(err, ErrInvalid) {
			t.Errorf("GetPayment(%q) err = %v", bad, err)
		}
		if _, _, err := s.ListForCustomer(ctx, good, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("ListForCustomer(%q) err = %v", bad, err)
		}
		if err := s.VoidCharge(ctx, good, bad, "", time.Now()); !errors.Is(err, ErrInvalid) {
			t.Errorf("VoidCharge(%q) err = %v", bad, err)
		}
		if _, err := s.FinishPayment(ctx, bad, good, "succeeded", "", "", time.Now()); !errors.Is(err, ErrInvalid) {
			t.Errorf("FinishPayment(%q) err = %v", bad, err)
		}
		if _, err := s.AddRefund(ctx, paysvc.Refund{ID: bad, TenantID: good, PaymentID: good, IdempotencyKey: "k", At: time.Now()}); !errors.Is(err, ErrInvalid) {
			t.Errorf("AddRefund(%q) err = %v", bad, err)
		}
	}
}

func TestDBErrorHoldsNoDetail(t *testing.T) {
	err := final("get charge", errors.New("SYNTH secret detail"))
	if err.Error() != "paypg: get charge" {
		t.Errorf("final = %q", err)
	}
}
