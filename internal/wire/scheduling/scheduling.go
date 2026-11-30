package scheduling

import (
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedhttp"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// The scheduling stores meet what schedapi publishes them as.
var (
	_ schedapi.Staff         = (*catalogpg.Store)(nil)
	_ schedapi.BookableTypes = (*catalogpg.Store)(nil)
	_ schedsvc.Zones         = (*catalogpg.Store)(nil)
)

// Module is the neutral scheduling base module (plan v2, step 4): staff
// members' schedules, bookable types and appointments. It publishes its
// services under the schedapi names, and its Layer for an industry layer
// to register words, links and access rules in its own Data hook; its
// Jobs hook freezes the Layer. Until the customers module is on main it
// reads customers through the client record.
func Module() module.Module {
	return module.Module{Name: "scheduling", Requires: []string{"customers"}, Migrations: schedmigrations.FS,
		Data: func(c *module.Context) error {
			clients, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			if !ok {
				return errors.New("scheduling needs the client record")
			}
			store, err := schedpg.New(c.Pool)
			if err != nil {
				return errors.New("appointment store")
			}
			sched, err := schedsvc.New(store, pgpolicy.New(c.Pool), audit.NewWriter(pgstore.New(c.Pool)), clients, time.Now)
			if err != nil {
				return errors.New("appointment service")
			}
			catalog, err := catalogpg.New(c.Pool)
			if err != nil {
				return errors.New("scheduling catalog")
			}
			layer := schedapi.NewLayer()
			sched.UseLayer(layer)
			for name, v := range map[string]any{
				schedapi.ServiceAppointments:  sched,
				schedapi.ServiceBookableTypes: catalog,
				schedapi.ServiceStaff:         catalog,
				schedapi.ServiceLayer:         layer,
			} {
				if err := c.Provide(name, v); err != nil {
					return errors.New("scheduling services")
				}
			}
			wireutil.AddRoutes(c, schedhttp.Routes(schedhttp.Deps{Schedule: sched, Types: catalog, Words: layer.Words}))
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if layer, ok := module.Get[*schedapi.Layer](c, schedapi.ServiceLayer); ok {
				layer.Freeze()
			}
			return nil
		}}
}
