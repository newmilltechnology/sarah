// Package clinicwire builds the clinic data services (client record,
// scheduling and the clinical layer) for the seed and acceptance code,
// through the same wiring the server's assembly uses. The server builds
// the same services through its modules.
package clinicwire

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/clinical"
	"newmill-platform/internal/wire/customers"
	"newmill-platform/internal/wire/scheduling"
	"newmill-platform/internal/wire/wireutil"
)

// ClinicData is the clinic data services (client record and scheduling)
// and their routes, for the seed and acceptance code; the server builds
// the same through its modules.
type ClinicData struct {
	server.DataDeps // the routes, for server.Deps.Data
	Clients         *custsvc.Service
	Notes           *notes.Service
	CareTeam        *careteam.Service
	Schedule        *schedsvc.Service
	ApptTypes       *catalogpg.Store
}

// DataDeps builds ClinicData over PostgreSQL, and the relay for the
// care-team outbox.
func DataDeps(pool *pgxpool.Pool, fieldKey []byte) (ClinicData, *audit.Relay, error) {
	relay := audit.NewRelay(pgstore.New(pool))
	deps := server.Deps{Relay: relay}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps}
	for _, m := range []module.Module{customers.Module(), scheduling.Module(), clinical.Module()} {
		if err := m.Data(c); err != nil {
			return ClinicData{}, nil, err
		}
	}
	out := ClinicData{DataDeps: deps.Data}
	out.Clients, _ = module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	out.Notes, _ = module.Get[*notes.Service](c, wireutil.ServiceNotes)
	out.CareTeam, _ = module.Get[*careteam.Service](c, wireutil.ServiceCareTeam)
	out.Schedule, _ = module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
	out.ApptTypes, _ = module.Get[*catalogpg.Store](c, schedapi.ServiceBookableTypes)
	return out, relay, nil
}
