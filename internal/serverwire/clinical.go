package serverwire

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/careteam/pgcareteam"
	"newmill-platform/internal/module"
	clinicalmigrations "newmill-platform/internal/modules/clinical/migrations"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/clinical/notes/notespg"
	"newmill-platform/internal/modules/customers/clienthttp"
	"newmill-platform/internal/modules/customers/clientsvc"
)

// ClinicalModule is the clinical layer over the customer record: notes and
// the care team, with their routes. The client routes stay with
// CustomersModule; clienthttp.Routes mounts only the groups whose service
// is set, so Clients is left unset here.
func ClinicalModule() module.Module {
	return module.Module{Name: "clinical", Requires: []string{"customers", "scheduling"}, Migrations: clinicalmigrations.FS,
		Data: func(c *module.Context) error {
			if _, ok := module.Get[*clientsvc.Service](c, ServiceClients); !ok {
				return errors.New("clinical needs the customer record")
			}
			writer := audit.NewWriter(pgstore.New(c.Pool))
			policies := pgpolicy.New(c.Pool)
			noteStore, err := notespg.New(c.Pool, c.FieldKey)
			if err != nil {
				return errors.New("note store")
			}
			noteSvc, err := notes.NewService(noteStore, policies, writer, time.Now)
			if err != nil {
				return errors.New("note service")
			}
			team, err := careteam.NewService(pgcareteam.New(c.Pool), writer, "server")
			if err != nil {
				return errors.New("care team service")
			}
			for name, v := range map[string]any{ServiceNotes: noteSvc, ServiceCareTeam: team} {
				if err := c.Provide(name, v); err != nil {
					return errors.New("clinical services")
				}
			}
			relay := c.Deps.Relay
			addRoutes(c, clienthttp.Routes(clienthttp.Deps{Notes: noteSvc, CareTeam: team,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				}}))
			return nil
		}}
}
