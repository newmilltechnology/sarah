package serverwire

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/stafftime"
	stmigrations "newmill-platform/internal/modules/stafftime/migrations"
	"newmill-platform/internal/modules/stafftime/sthttp"
	"newmill-platform/internal/modules/stafftime/stpg"
)

// StaffTimeModule is staff time, a neutral base module: clock in and out,
// timesheets, approval, and a payroll export file (CSV) an administrator
// downloads. It connects to no payroll vendor. It reads scheduling's
// "scheduling.staff" optionally, with no Requires (R: core, 2026-11-23);
// until that service is on main, timesheets show no scheduled hours.
func StaffTimeModule() module.Module {
	return module.Module{Name: stafftime.ModuleName, Migrations: stmigrations.FS, Settings: stafftime.Settings,
		Data: func(c *module.Context) error {
			if c.Settings == nil {
				return errors.New("staff time needs settings")
			}
			set, relay := c.Settings, c.Deps.Relay
			svc, err := stafftime.New(stafftime.Deps{
				Store:  stpg.New(c.Pool, false),
				Writer: audit.NewWriter(pgstore.New(c.Pool)),
				Config: func(ctx context.Context, tenantID string) (stafftime.Config, error) {
					return stafftime.LoadConfig(ctx, set, tenantID)
				},
				Staff: pgusers.New(c.Pool),
				Now:   time.Now,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("staff time service")
			}
			if err := c.Provide(stafftime.ServiceTime, svc); err != nil {
				return errors.New("staff time service")
			}
			addRoutes(c, sthttp.Routes(svc))
			return nil
		}}
}
