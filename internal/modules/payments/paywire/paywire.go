// Package paywire builds the payments service a running server uses, from
// the database and the core's settings. The registry's PaymentsModule calls
// New in its Data hook and publishes the service under paysvc.ServiceName,
// so a module after it (invoicing, property) can post charges and read
// ledgers through it.
//
// The card processor is fakeproc until Nicky approves a vendor by name
// (WO 000198 D2). The fake knows only its own SYNTH tokens: any other token
// is declined, so no real card is ever charged or reported as paid.
package paywire

import (
	"context"
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paypg"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
)

// New returns the payments service over pool, reading each business's
// payments settings from s.
func New(pool tenancy.Pool, s *settings.Settings) (*paysvc.Service, error) {
	if pool == nil || s == nil {
		return nil, errors.New("paywire: pool and settings are required")
	}
	store, err := paypg.New(pool)
	if err != nil {
		return nil, err
	}
	return paysvc.NewService(store, pgpolicy.New(pool), audit.NewWriter(pgstore.New(pool)),
		fakeproc.New(), Config{Settings: s}, NoPrices{}, nil)
}

// Config reads a business's payments settings through the core.
type Config struct{ Settings *settings.Settings }

// Config implements paysvc.ConfigSource.
func (c Config) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	return payments.LoadConfig(ctx, c.Settings, tenantID)
}

// NoPrices is the price lookup until a booking-type price source is wired
// (the estimates module owns prices): it knows no price, so an attended
// booking adds no fee. Late-cancel and no-show fees come from settings and
// are unaffected.
type NoPrices struct{}

// BookingPrice implements payments.PriceLookup.
func (NoPrices) BookingPrice(context.Context, string, string) (payments.Money, bool, error) {
	return payments.Money{}, false, nil
}
