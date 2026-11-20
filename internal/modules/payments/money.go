package payments

import (
	"errors"
	"strconv"
)

// USD is the only currency the module accepts for now.
const USD = "USD"

// ErrCurrencyMismatch is returned when two amounts of different currencies
// are combined.
var ErrCurrencyMismatch = errors.New("payments: currency mismatch")

// Money is an amount in minor units (cents) of a currency.
type Money struct {
	Cents    int64
	Currency string
}

// Dollars returns an amount of cents in USD.
func Dollars(cents int64) Money { return Money{Cents: cents, Currency: USD} }

// Add returns m plus o. It refuses amounts of different currencies.
func (m Money) Add(o Money) (Money, error) {
	if m.Currency != o.Currency {
		return Money{}, ErrCurrencyMismatch
	}
	return Money{Cents: m.Cents + o.Cents, Currency: m.Currency}, nil
}

// Sub returns m minus o. It refuses amounts of different currencies.
func (m Money) Sub(o Money) (Money, error) {
	if m.Currency != o.Currency {
		return Money{}, ErrCurrencyMismatch
	}
	return Money{Cents: m.Cents - o.Cents, Currency: m.Currency}, nil
}

// String formats m as "USD 12.34", or "USD -12.34" when negative.
func (m Money) String() string {
	c := m.Cents
	sign := ""
	if c < 0 {
		sign = "-"
		c = -c
	}
	frac := strconv.FormatInt(c%100, 10)
	if len(frac) < 2 {
		frac = "0" + frac
	}
	return m.Currency + " " + sign + strconv.FormatInt(c/100, 10) + "." + frac
}
