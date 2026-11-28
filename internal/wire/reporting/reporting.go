package reporting

import (
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	reportingm "newmill-platform/internal/modules/reporting"
	"newmill-platform/internal/modules/reporting/reporthttp"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// Module is reporting: reports, dashboards and CSV export, a neutral base
// module. It comes first in an assembly, so every module after it may add
// its own reports to the registry it publishes as reporting.ServiceName,
// when module.Get finds it (no Requires entry). It owns no tables and no
// queries: each report runs through its own module's service as the
// signed-in actor. Its Jobs hook runs after every Data hook and closes
// the registry.
func Module() module.Module {
	return module.Module{Name: "reporting", Settings: reportingm.Settings,
		Data: func(c *module.Context) error {
			reg := reportingm.NewRegistry()
			var set reportingm.SettingsReader
			if c.Settings != nil {
				set = c.Settings
			}
			svc, err := reportingm.New(reg, pgpolicy.New(c.Pool), audit.NewWriter(pgstore.New(c.Pool)), set)
			if err != nil {
				return errors.New("reporting service")
			}
			if err := c.Provide(reportingm.ServiceName, reg); err != nil {
				return errors.New("reporting registry")
			}
			wireutil.AddRoutes(c, reporthttp.Routes(reporthttp.Deps{Reports: svc}))
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*reportingm.Registry](c, reportingm.ServiceName); ok {
				reg.Close()
			}
			return nil
		}}
}
