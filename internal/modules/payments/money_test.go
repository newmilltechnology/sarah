package payments

import (
	"errors"
	"testing"
)

func TestMoneyAddSub(t *testing.T) {
	a, b := Dollars(1250), Dollars(300)
	sum, err := a.Add(b)
	if err != nil || sum != Dollars(1550) {
		t.Fatalf("Add = %v, %v", sum, err)
	}
	diff, err := b.Sub(a)
	if err != nil || diff != Dollars(-950) {
		t.Fatalf("Sub = %v, %v", diff, err)
	}
	other := Money{Cents: 1, Currency: "EUR"}
	if _, err := a.Add(other); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("Add mixed currency err = %v", err)
	}
	if _, err := a.Sub(other); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("Sub mixed currency err = %v", err)
	}
}

func TestMoneyString(t *testing.T) {
	for _, tc := range []struct {
		m    Money
		want string
	}{
		{Dollars(1234), "USD 12.34"},
		{Dollars(5), "USD 0.05"},
		{Dollars(0), "USD 0.00"},
		{Dollars(-1234), "USD -12.34"},
		{Dollars(-7), "USD -0.07"},
		{Dollars(100000), "USD 1000.00"},
	} {
		if got := tc.m.String(); got != tc.want {
			t.Errorf("%d cents = %q, want %q", tc.m.Cents, got, tc.want)
		}
	}
}
