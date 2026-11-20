package payments_test

import (
	"reflect"
	"strings"
	"testing"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor"
)

// TestNoPlaceForCardData walks every exported struct of payments and
// processor: no field may be named for a card number, expiry or security
// code, so card data has nowhere to live in Bedstone.
func TestNoPlaceForCardData(t *testing.T) {
	banned := []string{"card", "pan", "cvc", "cvv", "expir", "number"}
	for _, v := range []any{
		payments.Money{}, payments.Charge{}, payments.Payment{}, payments.Config{},
		payments.AppointmentOutcome{}, payments.ManifestField{}, payments.ModuleManifest{},
		payments.FieldError{},
		processor.ChargeRequest{}, processor.ChargeResult{}, processor.RefundRequest{},
		processor.RefundResult{}, processor.InvalidField{},
	} {
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			for _, b := range banned {
				if strings.Contains(name, b) {
					t.Errorf("%s.%s: a field named for card data", typ, typ.Field(i).Name)
				}
			}
		}
	}
}
