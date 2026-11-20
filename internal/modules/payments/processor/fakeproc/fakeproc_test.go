package fakeproc

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor"
)

const synthRef = "aaaaaaaa-6666-4666-8666-666666666666"

func req(key, token string, cents int64) processor.ChargeRequest {
	return processor.ChargeRequest{
		IdempotencyKey: key, Amount: payments.Dollars(cents),
		PaymentMethodToken: token, Reference: synthRef,
	}
}

func TestChargeOutcomes(t *testing.T) {
	ctx := context.Background()
	f := New()
	if f.Name() != "fake" {
		t.Errorf("Name = %q", f.Name())
	}
	for _, tc := range []struct {
		token, decline string
		status         payments.PaymentStatus
	}{
		{TokenOK, "", payments.Succeeded},
		{TokenDecline, "card_declined", payments.Failed},
		{"SYNTH-tok-unknown", "invalid_token", payments.Failed},
	} {
		res, err := f.Charge(ctx, req("SYNTH-key-"+tc.token, tc.token, 15000))
		if err != nil || res.Status != tc.status || res.DeclineCode != tc.decline {
			t.Errorf("%s: %+v, %v", tc.token, res, err)
		}
		if !strings.HasPrefix(res.ProcessorRef, "SYNTH-fake-ch-") {
			t.Errorf("%s: ref %q", tc.token, res.ProcessorRef)
		}
	}
}

func TestErrorThenRetry(t *testing.T) {
	ctx := context.Background()
	f := New()
	r := req("SYNTH-key-e", TokenError, 15000)
	if _, err := f.Charge(ctx, r); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("first try err = %v", err)
	}
	res, err := f.Charge(ctx, r)
	if err != nil || res.Status != payments.Succeeded {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	again, err := f.Charge(ctx, r)
	if err != nil || again != res {
		t.Errorf("third call = %+v, %v; want the same result", again, err)
	}
}

func TestIdempotency(t *testing.T) {
	ctx := context.Background()
	f := New()
	r := req("SYNTH-key-i", TokenOK, 15000)
	first, err := f.Charge(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.Charge(ctx, r)
	if err != nil || second != first {
		t.Errorf("replay = %+v, %v; want %+v", second, err, first)
	}
	changed := r
	changed.Amount = payments.Dollars(15001)
	if _, err := f.Charge(ctx, changed); !errors.Is(err, processor.ErrInvalidRequest) {
		t.Errorf("key reused with another amount err = %v", err)
	}
	changed = r
	changed.PaymentMethodToken = TokenDecline
	if _, err := f.Charge(ctx, changed); !errors.Is(err, processor.ErrInvalidRequest) {
		t.Errorf("key reused with another token err = %v", err)
	}
	if _, err := f.Charge(ctx, req("", TokenOK, 1)); !errors.Is(err, processor.ErrInvalidRequest) {
		t.Errorf("invalid request err = %v", err)
	}
}

func TestRefunds(t *testing.T) {
	ctx := context.Background()
	f := New()
	ok, _ := f.Charge(ctx, req("SYNTH-key-ok", TokenOK, 10000))
	declined, _ := f.Charge(ctx, req("SYNTH-key-dec", TokenDecline, 10000))
	refund := func(key, ref string, cents int64) (processor.RefundResult, error) {
		return f.Refund(ctx, processor.RefundRequest{IdempotencyKey: key, ProcessorRef: ref, Amount: payments.Dollars(cents)})
	}
	r1, err := refund("SYNTH-r1", ok.ProcessorRef, 4000)
	if err != nil || !strings.HasPrefix(r1.RefundRef, "SYNTH-fake-re-") {
		t.Fatalf("refund = %+v, %v", r1, err)
	}
	if again, err := refund("SYNTH-r1", ok.ProcessorRef, 4000); err != nil || again != r1 {
		t.Errorf("refund replay = %+v, %v", again, err)
	}
	if _, err := refund("SYNTH-r2", ok.ProcessorRef, 6001); !errors.Is(err, processor.ErrRefundTooLarge) {
		t.Errorf("over-refund err = %v", err)
	}
	if _, err := refund("SYNTH-r3", ok.ProcessorRef, 6000); err != nil {
		t.Errorf("rest of the refund err = %v", err)
	}
	if _, err := refund("SYNTH-r4", ok.ProcessorRef, 1); !errors.Is(err, processor.ErrRefundTooLarge) {
		t.Errorf("refund past full err = %v", err)
	}
	if _, err := refund("SYNTH-r5", declined.ProcessorRef, 100); !errors.Is(err, processor.ErrUnknownCharge) {
		t.Errorf("refund of declined err = %v", err)
	}
	if _, err := refund("SYNTH-r6", "SYNTH-fake-ch-999", 100); !errors.Is(err, processor.ErrUnknownCharge) {
		t.Errorf("refund of unknown err = %v", err)
	}
	if _, err := refund("SYNTH-r1", ok.ProcessorRef, 1); !errors.Is(err, processor.ErrInvalidRequest) {
		t.Errorf("refund key reused err = %v", err)
	}
}

func TestRequestsHoldOnlyFourFields(t *testing.T) {
	ctx := context.Background()
	f := New()
	_, _ = f.Charge(ctx, req("SYNTH-key-a", TokenOK, 100))
	_, _ = f.Charge(ctx, req("SYNTH-key-b", TokenDecline, 200))
	got := f.Requests()
	if len(got) != 2 || got[0].IdempotencyKey != "SYNTH-key-a" || got[1].Amount.Cents != 200 {
		t.Fatalf("Requests = %+v", got)
	}
	got[0].IdempotencyKey = "SYNTH-changed"
	if f.Requests()[0].IdempotencyKey != "SYNTH-key-a" {
		t.Error("Requests returned a shared slice")
	}
	typ := reflect.TypeOf(processor.ChargeRequest{})
	want := []string{"IdempotencyKey", "Amount", "PaymentMethodToken", "Reference"}
	if typ.NumField() != len(want) {
		t.Fatalf("ChargeRequest has %d fields, want %d: a processor receives nothing more", typ.NumField(), len(want))
	}
	for i, n := range want {
		if typ.Field(i).Name != n {
			t.Errorf("field %d = %s, want %s", i, typ.Field(i).Name, n)
		}
	}
}

func TestConcurrentCharges(t *testing.T) {
	ctx := context.Background()
	f := New()
	done := make(chan processor.ChargeResult, 20)
	for i := 0; i < 20; i++ {
		go func() {
			res, _ := f.Charge(ctx, req("SYNTH-key-same", TokenOK, 500))
			done <- res
		}()
	}
	first := <-done
	for i := 1; i < 20; i++ {
		if r := <-done; r != first {
			t.Errorf("concurrent replay %d = %+v, want %+v", i, r, first)
		}
	}
}
