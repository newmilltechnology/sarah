package serverwire

import (
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invhttp"
	"newmill-platform/internal/modules/invoicing/invpg"
	"newmill-platform/internal/modules/invoicing/invsvc"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	"newmill-platform/internal/modules/payments/paysvc"
)

// InvoicingModule is quotes and invoices, a neutral base module. Issuing an
// invoice posts one charge to payments and voiding voids it; payments keeps
// payments, refunds and balances. Prices come from the caller.
//
// TODO(documents): once the documents module is on main, Requires gains
// "documents" and invoicingData passes documents' Put as Files and registers
// the invoice owner (see the invoicing thread's documents hookup). Until then
// an invoice issues without a PDF, and POST /v1/invoices/{id}/pdf answers
// internal.
func InvoicingModule() module.Module {
	return module.Module{Name: invsvc.ServiceName, Requires: []string{"payments"}, Migrations: invmigrations.FS,
		Settings: invoicing.Settings, Data: invoicingData}
}

// invoicingData builds the service over payments' service, publishes it as
// invsvc.ServiceName for layers after it (estimates, later), and mounts the
// staff routes.
func invoicingData(c *module.Context) error {
	pay, ok := module.Get[*paysvc.Service](c, paysvc.ServiceName)
	if !ok || c.Settings == nil {
		return errors.New("invoicing needs payments and settings")
	}
	store, err := invpg.New(c.Pool)
	if err != nil {
		return errors.New("invoicing store")
	}
	svc, err := invsvc.New(invsvc.Deps{Store: store, Policies: pgpolicy.New(c.Pool),
		Writer: audit.NewWriter(pgstore.New(c.Pool)), Charges: pay, Config: c.Settings, Clock: time.Now, Zone: time.Local})
	if err != nil {
		return errors.New("invoicing service")
	}
	if err := c.Provide(invsvc.ServiceName, svc); err != nil {
		return errors.New("invoicing service name")
	}
	addRoutes(c, invhttp.Routes(svc))
	return nil
}
