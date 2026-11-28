// Package payments is the payments module's wiring.
package payments

import (
	"errors"

	"newmill-platform/internal/module"
	paymentsm "newmill-platform/internal/modules/payments"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/paywire"
)

// Module is charges, payments and the ledger. It publishes its service as
// paysvc.ServiceName ("payments") for the modules after it.
func Module() module.Module {
	return module.Module{Name: "payments", Migrations: paymigrations.FS, Settings: paymentsm.Settings,
		Data: func(c *module.Context) error {
			svc, err := paywire.New(c.Pool, c.Settings)
			if err != nil {
				return errors.New("payments service")
			}
			return c.Provide(paysvc.ServiceName, svc)
		}}
}
