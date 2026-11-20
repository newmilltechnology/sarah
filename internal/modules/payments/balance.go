package payments

import "errors"

// Errors Balance returns for rows it cannot add up together.
var (
	ErrMixedTenants = errors.New("payments: rows of more than one tenant")
	ErrMixedClients = errors.New("payments: rows of more than one client")
)

// Balance returns what one client owes: the sum of non-voided charges minus,
// for each succeeded, refunded or partly refunded payment, its Amount less its
// Refunded. Positive means the client owes; negative means a credit. Pending
// and failed payments count for nothing. It refuses rows of another currency
// than USD, and rows of more than one tenant or client.
func Balance(charges []Charge, payments []Payment) (Money, error) {
	total := Dollars(0)
	tenant, client := "", ""
	same := func(t, c string) error {
		if tenant == "" {
			tenant, client = t, c
			return nil
		}
		if t != tenant {
			return ErrMixedTenants
		}
		if c != client {
			return ErrMixedClients
		}
		return nil
	}
	var err error
	for _, c := range charges {
		if err = same(c.TenantID, c.ClientRef); err != nil {
			return Money{}, err
		}
		if c.Amount.Currency != USD {
			return Money{}, ErrCurrencyMismatch
		}
		if c.Voided {
			continue
		}
		if total, err = total.Add(c.Amount); err != nil {
			return Money{}, err
		}
	}
	for _, p := range payments {
		if err = same(p.TenantID, p.ClientRef); err != nil {
			return Money{}, err
		}
		if p.Amount.Currency != USD {
			return Money{}, ErrCurrencyMismatch
		}
		switch p.Status {
		case Succeeded, Refunded, PartlyRefunded:
		default:
			continue
		}
		kept := p.Amount.Cents - p.Refunded.Cents
		if total, err = total.Sub(Dollars(kept)); err != nil {
			return Money{}, err
		}
	}
	return total, nil
}
