// Package customers is the customers module's wiring: it builds the
// customer record's service and staff routes from its packages, and
// publishes the service for the modules after it. The core server
// assembles modules; a build that does not list this module links none
// of its code.
package customers

import (
	"context"
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custhttp"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	customersmigrations "newmill-platform/internal/modules/customers/migrations"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// ServiceCustomerDirectory is the customers directory (custapi.Directory).
const ServiceCustomerDirectory = "customers.directory"

// documentEraser gives the customers service the documents module's erase
// of every document of one owner, so an erased customer's documents go
// with the record.
type documentEraser struct{ docs *documents.Service }

func (d documentEraser) EraseOwned(ctx context.Context, job authz.SystemJob, tenantID, ownerType, ownerID string) error {
	_, err := d.docs.EraseOwned(ctx, job, tenantID, ownerType, ownerID)
	return err
}

// Module is the customer record: clients and their routes. Notes
// and the care team are the clinical module's (wire/clinical). It
// publishes the service, the directory and the registry layers add their
// words, rules and grants to in their own Data hooks; its Jobs hook, which
// runs after every Data hook, freezes the registry. With the documents
// module earlier in the build it registers the "customer" owner type, and
// erasing a customer erases their documents with them.
func Module() module.Module {
	return module.Module{Name: "customers", Migrations: customersmigrations.FS,
		Data: func(c *module.Context) error {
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
			if c.Provide(wireutil.ServiceCustomers, clients) != nil ||
				c.Provide(ServiceCustomerDirectory, custapi.Directory(clients)) != nil ||
				c.Provide(custsvc.ServiceRegistry, clients.Registry()) != nil {
				return errors.New("customers services")
			}
			if docs, ok := module.Get[*documents.Service](c, documents.ServiceName); ok {
				if err := docs.Owners().AddOwner(customerOwner(clients)); err != nil {
					return errors.New("customers document owner")
				}
				clients.SetDocumentEraser(documentEraser{docs: docs})
			}
			wireutil.AddRoutes(c, custhttp.Routes(custhttp.Deps{Customers: clients}))
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*custsvc.Registry](c, custsvc.ServiceRegistry); ok {
				reg.Freeze()
			}
			return nil
		}}
}

// customerOwner is the documents owner type of a customer record: it exists
// while the customers module confirms it, and the documents group's grants
// decide read and write on top of the customers module's own read check.
func customerOwner(clients *custsvc.Service) documents.Owner {
	reg := clients.Registry()
	may := func(ctx context.Context, a authz.Actor, id string, actions ...custperm.Action) error {
		if err := clients.Exists(ctx, a.TenantID, a, id); err != nil {
			return err
		}
		for _, act := range actions {
			if reg.Allowed(a, a.TenantID, id, custperm.GroupDocuments, act) {
				return nil
			}
		}
		return custapi.ErrNotFound
	}
	return documents.Owner{Type: custsvc.OwnerType, Module: "customers", Class: phiguard.P1,
		Exists: func(ctx context.Context, tenantID, id string) error {
			if ok, err := clients.RecordExists(ctx, tenantID, id); err != nil || !ok {
				return custapi.ErrNotFound
			}
			return nil
		},
		MayRead: func(ctx context.Context, a authz.Actor, id string) error {
			return may(ctx, a, id, custperm.ActionRead)
		},
		MayWrite: func(ctx context.Context, a authz.Actor, id string) error {
			return may(ctx, a, id, custperm.ActionWrite, custperm.ActionUpload)
		}}
}

// The registry must keep the shapes serverwire asks of it for /v1/me (the
// words and customer_write); the core names no module type, so these lines
// stop the two drifting apart.
var (
	_ interface{ WordMap() map[string]string }      = (*custsvc.Registry)(nil)
	_ interface{ MayWriteContact(authz.Role) bool } = (*custsvc.Registry)(nil)
)
