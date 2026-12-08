// Package swim wires swim lessons into a build: its tables, its service
// and its staff routes under /v1/swim.
//
// It requires customers, whose read rule decides who may see a swimmer
// and a swimmer's guardians. It is in no assembly yet: the swim school
// build's assembly is core's, at merge.
package swim

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/modules/customers/custsvc"
	sw "newmill-platform/internal/modules/swim"
	swimmigrations "newmill-platform/internal/modules/swim/migrations"
	"newmill-platform/internal/modules/swim/swimhttp"
	"newmill-platform/internal/modules/swim/swimpg"
	"newmill-platform/internal/wire/wireutil"
)

// Module is swim lessons.
func Module() module.Module {
	return module.Module{Name: sw.ModuleName, Requires: []string{"customers"}, Migrations: swimmigrations.FS,
		Data: func(c *module.Context) error {
			cust, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			if !ok {
				return errors.New("swim needs customers")
			}
			relay := c.Deps.Relay
			svc, err := sw.New(sw.Deps{
				Store:     swimpg.New(c.Pool, false),
				Writer:    audit.NewWriter(pgstore.New(c.Pool)),
				Customers: CustomersFrom(cust.GetSummary),
				Now:       time.Now,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("swim service")
			}
			if c.Provide(wireutil.ServiceActsFor, svc) != nil || c.Provide(wireutil.ServiceLevelCheck, svc) != nil {
				return errors.New("swim checks")
			}
			if err := c.Provide(sw.ServiceName, svc); err != nil {
				return errors.New("swim service")
			}
			// Instructors read a swimmer's and a guardian's name and contact
			// (the customers contact group), nothing else of the record.
			if err := cust.Registry().AddPermissions([]custperm.Grant{
				{Role: authz.RoleInstructor, Group: custperm.GroupContact, Action: custperm.ActionRead},
			}); err != nil {
				return errors.New("swim customers grants")
			}
			wireutil.AddRoutes(c, swimhttp.Routes(svc))
			if err := providePortal(c, svc, cust); err != nil {
				return errors.New("swim portal pages")
			}
			return nil
		}}
}

// CustomersFrom is the customers module's read rule as a check.
func CustomersFrom[S any](get func(ctx context.Context, tenantID string, a authz.Actor, id string) (S, error)) sw.Customers {
	return func(ctx context.Context, a authz.Actor, id string) error {
		_, err := get(ctx, a.TenantID, a, id)
		return err
	}
}
