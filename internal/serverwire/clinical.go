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
	"newmill-platform/internal/modules/clinical/clinicalapi"
	"newmill-platform/internal/modules/clinical/clinicalhttp"
	"newmill-platform/internal/modules/clinical/clinicallayer"
	clinicalmigrations "newmill-platform/internal/modules/clinical/migrations"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/clinical/notes/notespg"
	"newmill-platform/internal/modules/clinical/profiles"
	"newmill-platform/internal/modules/clinical/profiles/profilespg"
	"newmill-platform/internal/modules/customers/custsvc"
)

// ClinicalModule is the clinical layer over the customer record: notes,
// the care team and the clinical profile, with their routes (clinicalhttp).
// The customer routes stay with CustomersModule. Its Data hook registers
// the layer with the customers registry (words, no erase, its grants, the
// care-team assignment rule) and publishes the care-team check and the
// claim patients under the clinicalapi names.
func ClinicalModule() module.Module {
	return module.Module{Name: "clinical", Requires: []string{"customers", "scheduling"}, Migrations: clinicalmigrations.FS,
		Data: func(c *module.Context) error {
			clients, ok := module.Get[*custsvc.Service](c, ServiceCustomers)
			if !ok {
				return errors.New("clinical needs the customer record")
			}
			reg, ok := module.Get[*custsvc.Registry](c, custsvc.ServiceRegistry)
			if !ok {
				return errors.New("clinical needs the customers registry")
			}
			writer := audit.NewWriter(pgstore.New(c.Pool))
			policies := pgpolicy.New(c.Pool)
			if err := clinicallayer.Register(reg, clinicallayer.Assignment(policies)); err != nil {
				return errors.New("clinical layer registration")
			}
			noteStore, err := notespg.New(c.Pool, c.FieldKey)
			if err != nil {
				return errors.New("note store")
			}
			noteSvc, err := notes.NewService(noteStore, policies, writer, time.Now)
			if err != nil {
				return errors.New("note service")
			}
			noteSvc.WithCustomers(clients)
			team, err := careteam.NewService(pgcareteam.New(c.Pool), writer, "server")
			if err != nil {
				return errors.New("care team service")
			}
			profiles.RegisterFields()
			profileStore, err := profilespg.New(c.Pool)
			if err != nil {
				return errors.New("profile store")
			}
			profileSvc, err := profiles.New(profileStore, clients, reg.Allowed, writer, time.Now)
			if err != nil {
				return errors.New("profile service")
			}
			for name, v := range map[string]any{
				ServiceNotes:                     noteSvc,
				ServiceCareTeam:                  team,
				clinicalapi.ServiceCareTeamCheck: clinicalapi.CareTeam(clinicallayer.CareTeamCheck{Customers: clients, Policies: policies}),
				clinicalapi.ServiceProfiles:      profileSvc,
				clinicalapi.ServiceClaimPatients: clinicalapi.ClaimPatients(clinicallayer.ClaimPatients{Details: clients, Sexes: profileSvc}),
			} {
				if err := c.Provide(name, v); err != nil {
					return errors.New("clinical services")
				}
			}
			relay := c.Deps.Relay
			addRoutes(c, clinicalhttp.Routes(clinicalhttp.Deps{Notes: noteSvc, CareTeam: team,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				}}))
			return nil
		}}
}
