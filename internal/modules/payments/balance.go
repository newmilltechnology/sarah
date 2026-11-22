package payments

import "errors"

// Errors Balance returns for rows it cannot add up together.
var (
	ErrMixedTenants  = errors.New("payments: rows of more than one tenant")
	ErrMixedAccounts = errors.New("payments: rows of more than one account or customer")
)

// partyOf is who a row is owed by, for adding up: the account when there is
// one, else the customer.
func partyOf(customer, account string) string {
	if account != "" {
		return "account:" + account
	}
	return "customer:" + customer
}

// Balance returns what one account (or, for rows without an account, one
// customer) owes: the sum of non-voided charges minus, for each succeeded,
// refunded or partly refunded payment, its Amount less its Refunded.
// Positive means owed; negative means a credit. Pending and failed payments
// count for nothing. It refuses rows of another currency than USD, and rows
// of more than one tenant or account.
func Balance(charges []Charge, payments []Payment) (Money, error) {
	total := Dollars(0)
	tenant, party := "", ""
	same := func(t, p string) error {
		if tenant == "" {
			tenant, party = t, p
			return nil
		}
		if t != tenant {
			return ErrMixedTenants
		}
		if p != party {
			return ErrMixedAccounts
		}
		return nil
	}
	var err error
	for _, c := range charges {
		if err = same(c.TenantID, partyOf(c.CustomerRef, c.AccountRef)); err != nil {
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
		if err = same(p.TenantID, partyOf(p.CustomerRef, p.AccountRef)); err != nil {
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
