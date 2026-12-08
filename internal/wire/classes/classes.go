// Package classes wires classes and their rosters into a build: its
// tables, its service and its staff routes under /v1/classes.
//
// It requires customers, whose read rule decides which customer may be
// booked. Instructors are checked against the core's users: active, and
// in a teaching role. Two hooks wait on core, at merge: who a customer
// may book for (ActsFor: customers' delegate link, or the swim module's
// guardian list), and a class's level (Eligible: the swim module's
// levels). Until then a customer books only for themself, and a class
// with a level takes no booking. The customer-facing methods have no
// route of their own: core wires them to the portal with the signed-in
// customer.
package classes

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	cls "newmill-platform/internal/modules/classes"
	"newmill-platform/internal/modules/classes/clshttp"
	"newmill-platform/internal/modules/classes/clspg"
	clsmigrations "newmill-platform/internal/modules/classes/migrations"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/wire/wireutil"
)

// Module is classes.
func Module() module.Module {
	return module.Module{Name: cls.ModuleName, Requires: []string{"customers"}, Migrations: clsmigrations.FS,
		Data: func(c *module.Context) error {
			cust, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			if !ok {
				return errors.New("classes needs customers")
			}
			store, err := clspg.New(c.Pool, false)
			if err != nil {
				return errors.New("classes store")
			}
			relay := c.Deps.Relay
			svc, err := cls.New(cls.Deps{
				Store:  store,
				Writer: audit.NewWriter(pgstore.New(c.Pool)),
				Customers: func(ctx context.Context, a authz.Actor, id string) error {
					_, err := cust.GetSummary(ctx, a.TenantID, a, id)
					return err
				},
				Staff: StaffFrom(pgusers.New(c.Pool).Get),
				Now:   time.Now,
				// The server runs on the business's own machine, so its
				// local clock gives the business's date and time zone.
				Today: func() time.Time { return time.Now().In(time.Local) },
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("classes service")
			}
			if err := c.Provide(cls.ServiceName, svc); err != nil {
				return errors.New("classes service")
			}
			wireutil.AddRoutes(c, clshttp.Routes(svc))
			return nil
		}}
}

// StaffFrom checks a user against the core's users: found, not disabled,
// and in a teaching role.
func StaffFrom(get func(ctx context.Context, tenantID, id string) (users.User, error)) cls.Staff {
	return func(ctx context.Context, tenantID, id string) error {
		u, err := get(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if u.DisabledAt != nil || !cls.DefaultTeachers(u.Role) {
			return errors.New("classes: not a teacher")
		}
		return nil
	}
}
