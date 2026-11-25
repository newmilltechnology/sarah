package serverwire

import (
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custhttp"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	customersmigrations "newmill-platform/internal/modules/customers/migrations"
)

// CustomersModule is the customer record: clients and their routes. Notes
// and the care team are the clinical module's (ClinicalModule).
func CustomersModule() module.Module {
	return module.Module{Name: "customers", Migrations: customersmigrations.FS, Data: func(c *module.Context) error {
		writer := audit.NewWriter(pgstore.New(c.Pool))
		policies := pgpolicy.New(c.Pool)
		store, err := custpg.New(c.Pool)
		if err != nil {
			return errors.New("client store")
		}
		clients, err := custsvc.New(store, policies, writer)
		if err != nil {
			return errors.New("client service")
		}
		if err := c.Provide(ServiceCustomers, clients); err != nil {
			return errors.New("customers services")
		}
		addRoutes(c, custhttp.Routes(custhttp.Deps{Customers: clients}))
		return nil
	}}
}
