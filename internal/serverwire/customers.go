package serverwire

import (
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/clienthttp"
	"newmill-platform/internal/modules/customers/clientpg"
	"newmill-platform/internal/modules/customers/clientsvc"
	customersmigrations "newmill-platform/internal/modules/customers/migrations"
)

// CustomersModule is the customer record: clients and their routes. Notes
// and the care team are the clinical module's (ClinicalModule).
func CustomersModule() module.Module {
	return module.Module{Name: "customers", Migrations: customersmigrations.FS, Data: func(c *module.Context) error {
		writer := audit.NewWriter(pgstore.New(c.Pool))
		policies := pgpolicy.New(c.Pool)
		store, err := clientpg.New(c.Pool)
		if err != nil {
			return errors.New("client store")
		}
		clients, err := clientsvc.New(store, policies, writer)
		if err != nil {
			return errors.New("client service")
		}
		if err := c.Provide(ServiceClients, clients); err != nil {
			return errors.New("customers services")
		}
		addRoutes(c, clienthttp.Routes(clienthttp.Deps{Clients: clients}))
		return nil
	}}
}
