package processor

import (
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/modules/payments"
)

func goodCharge() ChargeRequest {
	return ChargeRequest{
		IdempotencyKey: "SYNTH-key-1", Amount: payments.Dollars(15000),
		PaymentMethodToken: "SYNTH-tok-ok", Reference: "aaaaaaaa-6666-4666-8666-666666666666",
	}
}

func TestChargeRequestValidate(t *testing.T) {
	if err := goodCharge().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, field string
		edit        func(*ChargeRequest)
	}{
		{"no key", "idempotency_key", func(r *ChargeRequest) { r.IdempotencyKey = "" }},
		{"zero", "amount", func(r *ChargeRequest) { r.Amount = payments.Dollars(0) }},
		{"negative", "amount", func(r *ChargeRequest) { r.Amount = payments.Dollars(-5) }},
		{"currency", "amount", func(r *ChargeRequest) { r.Amount.Currency = "SYNTH" }},
		{"no token", "payment_method_token", func(r *ChargeRequest) { r.PaymentMethodToken = "" }},
		{"no reference", "reference", func(r *ChargeRequest) { r.Reference = "" }},
	} {
		r := goodCharge()
		tc.edit(&r)
		err := r.Validate()
		var inv *InvalidField
		if !errors.Is(err, ErrInvalidRequest) || !errors.As(err, &inv) || inv.Field != tc.field {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTH") {
			t.Errorf("%s: error repeats a value: %v", tc.name, err)
		}
	}
}

func TestRefundRequestValidate(t *testing.T) {
	good := RefundRequest{IdempotencyKey: "SYNTH-key-r", ProcessorRef: "SYNTH-fake-ch-1", Amount: payments.Dollars(100)}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, field string
		edit        func(*RefundRequest)
	}{
		{"no key", "idempotency_key", func(r *RefundRequest) { r.IdempotencyKey = "" }},
		{"no ref", "processor_ref", func(r *RefundRequest) { r.ProcessorRef = "" }},
		{"zero", "amount", func(r *RefundRequest) { r.Amount = payments.Dollars(0) }},
	} {
		r := good
		tc.edit(&r)
		var inv *InvalidField
		if err := r.Validate(); !errors.As(err, &inv) || inv.Field != tc.field {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}
