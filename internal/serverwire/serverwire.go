// Package serverwire builds the server's data services over PostgreSQL, for
// cmd/server and the acceptance tests alike.
package serverwire

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/keys/pgkeys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/tenants/pgtenants"
	coremigrations "newmill-platform/server/migrations"
)

// ClinicData is the clinic data services (client record and scheduling)
// and their routes, for the seed and acceptance code; the server builds the
// same through its modules.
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
	for _, m := range []module.Module{CustomersModule(), SchedulingModule(), ClinicalModule()} {
		if err := m.Data(c); err != nil {
			return ClinicData{}, nil, err
		}
	}
	out := ClinicData{DataDeps: deps.Data}
	out.Clients, _ = module.Get[*custsvc.Service](c, ServiceCustomers)
	out.Notes, _ = module.Get[*notes.Service](c, ServiceNotes)
	out.CareTeam, _ = module.Get[*careteam.Service](c, ServiceCareTeam)
	out.Schedule, _ = module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
	out.ApptTypes, _ = module.Get[*catalogpg.Store](c, schedapi.ServiceBookableTypes)
	return out, relay, nil
}

// The security-key relying party. The Wails window's page origin is
// http://wails.localhost; the packaged build's origin was checked for the
// installer (packaging/windows) and is the same.
const (
	KeyRPID   = "wails.localhost"
	KeyOrigin = "http://wails.localhost"
)

// Deps builds every server dependency for the build that carries every
// module (All). logger may be nil.
func Deps(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger) (server.Deps, error) {
	return DepsFor(pool, fieldKey, logger, All())
}

// Wired is a build's server dependencies, and the module context its
// modules' jobs read the services the modules published.
type Wired struct {
	Deps server.Deps
	ctx  *module.Context
	mods []module.Module
}

// DepsFor builds the core's dependencies and runs each module's Data hook;
// see Wire.
func DepsFor(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger, mods []module.Module) (server.Deps, error) {
	w, err := Wire(pool, fieldKey, logger, mods, nil)
	if err != nil {
		return server.Deps{}, err
	}
	return w.Deps, nil
}

// Wire builds the core's dependencies over pool, then runs each module's
// Data hook in order. A module not in mods is not wired.
// config is the server's configuration; modules see only their own keys
// (module.EnvFrom). nil gives them none.
func Wire(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger, mods []module.Module, config map[string]string) (*Wired, error) {
	if err := module.Check(coremigrations.FS, mods); err != nil {
		return nil, errors.New("module assembly")
	}
	registry := settings.NewRegistry()
	if err := registry.Register(settings.CoreDefs()...); err != nil {
		return nil, errors.New("core settings")
	}
	for _, defs := range module.Settings(mods) {
		if err := registry.Register(defs...); err != nil {
			return nil, errors.New("module settings")
		}
	}
	rp, err := keys.NewRelyingParty(KeyRPID, []string{KeyOrigin})
	if err != nil {
		return nil, errors.New("security key relying party")
	}
	set := &settings.Settings{Registry: registry, Store: pgsettings.New(pool)}
	deps := server.Deps{
		Users:        pgusers.New(pool),
		Sessions:     session.NewManager(pgsession.New(pool), time.Now),
		Audit:        audit.NewWriter(pgstore.New(pool)),
		Tenants:      pgtenants.New(pool),
		FieldKey:     fieldKey,
		Clock:        time.Now,
		Log:          logger,
		Keys:         pgkeys.New(pool),
		RelyingParty: rp,
		Relay:        audit.NewRelay(pgstore.New(pool)),
		Settings:     set,
	}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps, Settings: set, Env: module.EnvFrom(config)}
	for _, m := range mods {
		if m.Data == nil {
			continue
		}
		if err := m.Data(c); err != nil {
			return nil, err
		}
	}
	// The customers registry, in a build that carries the customers
	// module, gives /v1/me its words; the server function names no type
	// of its own, so the core keeps no module import.
	if words, ok := customerWordFunc(c); ok {
		deps.CustomerWords = words
	}
	return &Wired{Deps: deps, ctx: c, mods: mods}, nil
}

// Service returns the service a module published in the build's module
// context under name, and reports whether it is there. A caller that
// needs one reaches it by shape, as customerweb.Directory does, and the
// core never imports the module that published it.
func (w *Wired) Service(name string) (any, bool) {
	if w == nil || w.ctx == nil {
		return nil, false
	}
	return module.Get[any](w.ctx, name)
}

// The scheduling catalog gives a system job each clinician's time zone.
var _ schedsvc.Zones = (*catalogpg.Store)(nil)

// Jobs is the core's own jobs and every module's, over final, the server's
// dependencies as cmd/server completed them.
func (w *Wired) Jobs(final server.Deps) []server.Job {
	w.ctx.Deps = &final
	var jobs []server.Job
	for _, m := range w.mods {
		if m.Jobs != nil {
			jobs = append(jobs, m.Jobs(w.ctx)...)
		}
	}
	if final.Data.Files != nil {
		jobs = append(jobs, uploadSweep(final.Data.Files))
	}
	return jobs
}

// Start runs every module's Start hook with the server's context, once the
// dependencies are final.
func (w *Wired) Start(ctx context.Context, final server.Deps) {
	w.ctx.Deps = &final
	for _, m := range w.mods {
		if m.Start != nil {
			m.Start(ctx, w.ctx)
		}
	}
}
