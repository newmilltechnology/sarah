// Package customers is the customers module's wiring: it builds the
// customer record's service and staff routes from its packages, and
// publishes the service for the modules after it. The core server
// assembles modules; a build that does not list this module links none
// of its code.
package customers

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
	"newmill-platform/internal/wire/wireutil"
)

// Module is the customer record: clients and their routes. Notes and the
// care team are the clinical module's (wire/clinical).
func Module() module.Module {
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
		if err := c.Provide(wireutil.ServiceCustomers, clients); err != nil {
			return errors.New("customers services")
		}
		wireutil.AddRoutes(c, custhttp.Routes(custhttp.Deps{Customers: clients}))
		return nil
	}}
}
