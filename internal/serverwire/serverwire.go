// Package serverwire builds the server's data services over PostgreSQL, for
// cmd/server and the acceptance tests alike.
package serverwire

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/careteam/pgcareteam"
	"newmill-platform/internal/modules/clientrecord/clientpg"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/clientrecord/notes/notespg"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/server"
)

// DataDeps builds the services behind the data routes over PostgreSQL, all
// writing to one audit chain store, and the relay for the care-team outbox.
func DataDeps(pool *pgxpool.Pool, fieldKey []byte) (server.DataDeps, *audit.Relay, error) {
	chain := pgstore.New(pool)
	writer := audit.NewWriter(chain)
	policies := pgpolicy.New(pool)

	clientStore, err := clientpg.New(pool)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("client store")
	}
	clients, err := clientsvc.New(clientStore, policies, writer)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("client service")
	}
	noteStore, err := notespg.New(pool, fieldKey)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("note store")
	}
	noteSvc, err := notes.NewService(noteStore, policies, writer, time.Now)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("note service")
	}
	team, err := careteam.NewService(pgcareteam.New(pool), writer, "server")
	if err != nil {
		return server.DataDeps{}, nil, errors.New("care team service")
	}
	apptStore, err := schedpg.New(pool)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("appointment store")
	}
	sched, err := schedsvc.New(apptStore, policies, writer, clients, time.Now)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("schedule service")
	}
	catalog, err := catalogpg.New(pool)
	if err != nil {
		return server.DataDeps{}, nil, errors.New("appointment catalog")
	}
	return server.DataDeps{
		Clients: clients, Notes: noteSvc, CareTeam: team, Schedule: sched, ApptTypes: catalog,
	}, audit.NewRelay(chain), nil
}
