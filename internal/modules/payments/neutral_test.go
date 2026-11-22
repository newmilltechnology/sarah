package payments

import (
	"errors"
	"testing"
	"time"
)

const synthLease = "88888888-8888-4888-8888-888888888888"

// rentCharge is a charge as a property layer would post it: on a lease (the
// account) alone, a kind of its own, a month and a due date.
func rentCharge() Charge {
	return Charge{
		ID: synthID, TenantID: synthTenant, AccountRef: synthLease, Kind: "rent", Period: "2026-12",
		DueOn: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Amount: Dollars(150000), Synthetic: true, CreatedAt: synthAt,
	}
}

func TestNeutralChargeRules(t *testing.T) {
	if err := rentCharge().Validate(); err != nil {
		t.Fatalf("rent on an account: %v", err)
	}
	both := rentCharge()
	both.CustomerRef = synthClient
	if err := both.Validate(); err != nil {
		t.Errorf("customer and account: %v", err)
	}
	wo := rentCharge()
	wo.Kind, wo.Period, wo.DueOn, wo.Amount = WriteOff, "", time.Time{}, Dollars(-2500)
	if err := wo.Validate(); err != nil {
		t.Errorf("write-off: %v", err)
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Charge)
		field string
	}{
		{"nobody owes", func(c *Charge) { c.AccountRef = "" }, "customer_ref"},
		{"bad account", func(c *Charge) { c.AccountRef = synthBad }, "account_ref"},
		{"kind with capitals", func(c *Charge) { c.Kind = "Rent" }, "kind"},
		{"kind too short", func(c *Charge) { c.Kind = "r" }, "kind"},
		{"kind with a space", func(c *Charge) { c.Kind = "late fee" }, "kind"},
		{"month 13", func(c *Charge) { c.Period = "2026-13" }, "period"},
		{"year 1999", func(c *Charge) { c.Period = "1999-12" }, "period"},
		{"day in period", func(c *Charge) { c.Period = "2026-12-01" }, "period"},
		{"due with a time", func(c *Charge) { c.DueOn = c.DueOn.Add(time.Hour) }, "due_on"},
		{"due not UTC", func(c *Charge) { c.DueOn = time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("SYNTH", 3600)) }, "due_on"},
		{"negative rent", func(c *Charge) { c.Amount = Dollars(-100) }, "amount"},
		{"positive write-off", func(c *Charge) { c.Kind, c.Amount = WriteOff, Dollars(100) }, "amount"},
	} {
		c := rentCharge()
		tc.edit(&c)
		checkFieldErr(t, tc.name, c.Validate(), tc.field)
	}
}

func TestNeutralPaymentRules(t *testing.T) {
	p := goodPayment()
	p.CustomerRef, p.AccountRef = "", synthLease
	if err := p.Validate(); err != nil {
		t.Errorf("payment onto an account: %v", err)
	}
	p.AccountRef = ""
	checkFieldErr(t, "payment from nobody", p.Validate(), "customer_ref")
	p.AccountRef = synthBad
	checkFieldErr(t, "bad account", p.Validate(), "account_ref")
}

// TestBalancePerAccount shows rent can run on this module: a month's rent and
// a late fee on a lease, a payment onto the lease from one resident, and a
// write-off of the rest.
func TestBalancePerAccount(t *testing.T) {
	rent := rentCharge()
	late := rentCharge()
	late.ID, late.Kind, late.Amount = "bbbbbbbb-6666-4666-8666-666666666666", LateFee, Dollars(5000)
	paid := goodPayment()
	paid.CustomerRef, paid.AccountRef, paid.Amount = synthClient, synthLease, Dollars(100000)
	bal, err := Balance([]Charge{rent, late}, []Payment{paid})
	if err != nil || bal != Dollars(55000) {
		t.Fatalf("Balance = %v, %v; want USD 550.00 owed", bal, err)
	}
	wo := rentCharge()
	wo.ID, wo.Kind, wo.Period, wo.DueOn, wo.Amount = "cccccccc-6666-4666-8666-666666666666", WriteOff, "", time.Time{}, Dollars(-55000)
	if bal, err = Balance([]Charge{rent, late, wo}, []Payment{paid}); err != nil || bal != Dollars(0) {
		t.Errorf("after write-off = %v, %v; want 0", bal, err)
	}
	// A customer's own row and an account's row do not add up together.
	own := goodCharge()
	if _, err := Balance([]Charge{rent, own}, nil); !errors.Is(err, ErrMixedAccounts) {
		t.Errorf("account and customer rows together: err = %v", err)
	}
	other := rentCharge()
	other.AccountRef = "99999999-9999-4999-8999-999999999999"
	if _, err := Balance([]Charge{rent, other}, nil); !errors.Is(err, ErrMixedAccounts) {
		t.Errorf("two accounts together: err = %v", err)
	}
}

func TestValidPeriodAndIsDate(t *testing.T) {
	for p, want := range map[string]bool{"2026-01": true, "2199-12": true, "2000-01": true, "2026-00": false,
		"2200-01": false, "26-01": false, "2026-1": false, "2026/01": false, "+026-01": false, "": false} {
		if got := ValidPeriod(p); got != want {
			t.Errorf("ValidPeriod(%q) = %v", p, got)
		}
	}
	if !IsDate(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || IsDate(time.Date(2026, 12, 1, 0, 0, 1, 0, time.UTC)) {
		t.Error("IsDate")
	}
}
