package payments

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	synthTenant  = "11111111-1111-4111-8111-111111111111"
	synthTenant2 = "22222222-2222-4222-8222-222222222222"
	synthClient  = "33333333-3333-4333-8333-333333333333"
	synthClient2 = "44444444-4444-4444-8444-444444444444"
	synthAppt    = "55555555-5555-4555-8555-555555555555"
	synthID      = "aaaaaaaa-6666-4666-8666-666666666666"
	synthType    = "77777777-7777-4777-8777-777777777777"
	synthBad     = "SYNTH-not-a-uuid"
)

var synthAt = time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)

func goodCharge() Charge {
	return Charge{
		ID: synthID, TenantID: synthTenant, ClientRef: synthClient, AppointmentRef: synthAppt,
		Kind: SessionFee, Amount: Dollars(15000), Synthetic: true, CreatedAt: synthAt,
	}
}

func goodPayment() Payment {
	return Payment{
		ID: synthID, TenantID: synthTenant, ClientRef: synthClient, Amount: Dollars(15000),
		Method: Card, Status: Succeeded, ProcessorRef: "SYNTH-fake-ch-1",
		IdempotencyKey: "SYNTH-key-1", Synthetic: true, CreatedAt: synthAt, UpdatedAt: synthAt,
	}
}

func TestPaymentTransition(t *testing.T) {
	all := []PaymentStatus{Pending, Succeeded, Failed, Refunded, PartlyRefunded}
	allowed := map[[2]PaymentStatus]bool{
		{Pending, Succeeded}:             true,
		{Pending, Failed}:                true,
		{Succeeded, Refunded}:            true,
		{Succeeded, PartlyRefunded}:      true,
		{PartlyRefunded, PartlyRefunded}: true,
		{PartlyRefunded, Refunded}:       true,
	}
	for _, from := range all {
		for _, to := range all {
			err := PaymentTransition(from, to)
			if allowed[[2]PaymentStatus{from, to}] {
				if err != nil {
					t.Errorf("%s -> %s refused: %v", from, to, err)
				}
			} else if !errors.Is(err, ErrInvalidPaymentTransition) {
				t.Errorf("%s -> %s allowed", from, to)
			}
		}
	}
	for _, pair := range [][2]PaymentStatus{{"SYNTH", Succeeded}, {Pending, "SYNTH"}, {"", ""}} {
		err := PaymentTransition(pair[0], pair[1])
		if !errors.Is(err, ErrInvalidPaymentTransition) {
			t.Errorf("unknown pair %q allowed", pair)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTH") {
			t.Errorf("error repeats a status: %v", err)
		}
	}
}

// checkFieldErr asserts err names field and repeats none of the SYNTH values.
func checkFieldErr(t *testing.T, name string, err error, field string) {
	t.Helper()
	got, ok := IsFieldError(err)
	if !ok || got != field {
		t.Errorf("%s: err = %v, want field %q", name, err, field)
		return
	}
	for _, v := range []string{"SYNTH", synthTenant, synthClient, synthAppt, synthID, "150"} {
		if strings.Contains(err.Error(), v) {
			t.Errorf("%s: error text %q holds a value", name, err.Error())
		}
	}
}

func TestChargeValidate(t *testing.T) {
	if err := goodCharge().Validate(); err != nil {
		t.Fatalf("good charge: %v", err)
	}
	credit := goodCharge()
	credit.Kind, credit.Amount = Adjustment, Dollars(-500)
	if err := credit.Validate(); err != nil {
		t.Errorf("credit adjustment: %v", err)
	}
	noAppt := goodCharge()
	noAppt.AppointmentRef = ""
	if err := noAppt.Validate(); err != nil {
		t.Errorf("no appointment ref: %v", err)
	}
	vt := synthAt
	for _, tc := range []struct {
		name  string
		edit  func(*Charge)
		field string
	}{
		{"bad id", func(c *Charge) { c.ID = synthBad }, "id"},
		{"upper-case id", func(c *Charge) { c.ID = strings.ToUpper(synthID) }, "id"},
		{"bad tenant", func(c *Charge) { c.TenantID = "" }, "tenant_id"},
		{"bad client", func(c *Charge) { c.ClientRef = synthBad }, "client_ref"},
		{"bad appointment", func(c *Charge) { c.AppointmentRef = synthBad }, "appointment_ref"},
		{"bad kind", func(c *Charge) { c.Kind = "SYNTH" }, "kind"},
		{"other currency", func(c *Charge) { c.Amount = Money{Cents: 15000, Currency: "SYNTH"} }, "amount"},
		{"zero", func(c *Charge) { c.Amount = Dollars(0) }, "amount"},
		{"negative fee", func(c *Charge) { c.Amount = Dollars(-15000) }, "amount"},
		{"zero adjustment", func(c *Charge) { c.Kind, c.Amount = Adjustment, Dollars(0) }, "amount"},
		{"voided without time", func(c *Charge) { c.Voided = true }, "voided_at"},
		{"time without voided", func(c *Charge) { c.VoidedAt = &vt }, "voided_at"},
		{"no created_at", func(c *Charge) { c.CreatedAt = time.Time{} }, "created_at"},
	} {
		c := goodCharge()
		tc.edit(&c)
		checkFieldErr(t, tc.name, c.Validate(), tc.field)
	}
}

func TestPaymentValidate(t *testing.T) {
	if err := goodPayment().Validate(); err != nil {
		t.Fatalf("good payment: %v", err)
	}
	pendingCard := goodPayment()
	pendingCard.Status, pendingCard.ProcessorRef = Pending, ""
	if err := pendingCard.Validate(); err != nil {
		t.Errorf("pending card without ref: %v", err)
	}
	cash := goodPayment()
	cash.Method, cash.ProcessorRef = Cash, ""
	if err := cash.Validate(); err != nil {
		t.Errorf("cash: %v", err)
	}
	partly := goodPayment()
	partly.Status, partly.Refunded = PartlyRefunded, Dollars(5000)
	if err := partly.Validate(); err != nil {
		t.Errorf("partly refunded: %v", err)
	}
	full := goodPayment()
	full.Status, full.Refunded = Refunded, Dollars(15000)
	if err := full.Validate(); err != nil {
		t.Errorf("refunded: %v", err)
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Payment)
		field string
	}{
		{"bad id", func(p *Payment) { p.ID = synthBad }, "id"},
		{"bad tenant", func(p *Payment) { p.TenantID = synthBad }, "tenant_id"},
		{"bad client", func(p *Payment) { p.ClientRef = "" }, "client_ref"},
		{"bad appointment", func(p *Payment) { p.AppointmentRef = synthBad }, "appointment_ref"},
		{"zero amount", func(p *Payment) { p.Amount = Dollars(0) }, "amount"},
		{"negative amount", func(p *Payment) { p.Amount = Dollars(-1) }, "amount"},
		{"other currency", func(p *Payment) { p.Amount.Currency = "SYNTH" }, "amount"},
		{"bad method", func(p *Payment) { p.Method = "SYNTH" }, "method"},
		{"bad status", func(p *Payment) { p.Status = "SYNTH" }, "status"},
		{"card without ref", func(p *Payment) { p.ProcessorRef = "" }, "processor_ref"},
		{"cash with ref", func(p *Payment) { p.Method = Cash }, "processor_ref"},
		{"check with ref", func(p *Payment) { p.Method = Check }, "processor_ref"},
		{"no key", func(p *Payment) { p.IdempotencyKey = "" }, "idempotency_key"},
		{"refund on succeeded", func(p *Payment) { p.Refunded = Dollars(1) }, "refunded"},
		{"refund over amount", func(p *Payment) { p.Status, p.Refunded = PartlyRefunded, Dollars(15001) }, "refunded"},
		{"partly with nothing", func(p *Payment) { p.Status = PartlyRefunded }, "refunded"},
		{"partly with all", func(p *Payment) { p.Status, p.Refunded = PartlyRefunded, Dollars(15000) }, "refunded"},
		{"refunded short", func(p *Payment) { p.Status, p.Refunded = Refunded, Dollars(100) }, "refunded"},
		{"refund other currency", func(p *Payment) {
			p.Status, p.Refunded = PartlyRefunded, Money{Cents: 1, Currency: "SYNTH"}
		}, "refunded"},
		{"no created_at", func(p *Payment) { p.CreatedAt = time.Time{} }, "created_at"},
	} {
		p := goodPayment()
		tc.edit(&p)
		checkFieldErr(t, tc.name, p.Validate(), tc.field)
	}
}

func TestBalance(t *testing.T) {
	session := goodCharge()
	noShow := goodCharge()
	noShow.Kind, noShow.Amount = NoShowFee, Dollars(5000)
	voided := goodCharge()
	vt := synthAt
	voided.Amount, voided.Voided, voided.VoidedAt = Dollars(99999), true, &vt
	credit := goodCharge()
	credit.Kind, credit.Amount = Adjustment, Dollars(-2000)

	paid := goodPayment()
	paid.Amount = Dollars(10000)
	partly := goodPayment()
	partly.Amount, partly.Status, partly.Refunded = Dollars(6000), PartlyRefunded, Dollars(1000)
	refunded := goodPayment()
	refunded.Amount, refunded.Status, refunded.Refunded = Dollars(7000), Refunded, Dollars(7000)
	pending := goodPayment()
	pending.Status = Pending
	failed := goodPayment()
	failed.Status = Failed

	got, err := Balance(
		[]Charge{session, noShow, voided, credit},
		[]Payment{paid, partly, refunded, pending, failed},
	)
	// 15000 + 5000 - 2000 = 18000 owed; paid 10000 + (6000-1000) + 0 = 15000.
	if err != nil || got != Dollars(3000) {
		t.Fatalf("Balance = %v, %v; want USD 30.00", got, err)
	}
	if got, err := Balance(nil, nil); err != nil || got != Dollars(0) {
		t.Errorf("empty Balance = %v, %v", got, err)
	}

	otherTenant := goodCharge()
	otherTenant.TenantID = synthTenant2
	if _, err := Balance([]Charge{session, otherTenant}, nil); !errors.Is(err, ErrMixedTenants) {
		t.Errorf("mixed tenants err = %v", err)
	}
	otherClient := goodPayment()
	otherClient.ClientRef = synthClient2
	if _, err := Balance([]Charge{session}, []Payment{otherClient}); !errors.Is(err, ErrMixedClients) {
		t.Errorf("mixed clients err = %v", err)
	}
	euro := goodCharge()
	euro.Amount.Currency = "EUR"
	if _, err := Balance([]Charge{euro}, nil); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("currency err = %v", err)
	}
	euroPay := goodPayment()
	euroPay.Amount.Currency = "EUR"
	if _, err := Balance(nil, []Payment{euroPay}); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("payment currency err = %v", err)
	}
}
