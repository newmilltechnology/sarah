// Package serverwire builds the server's data services over PostgreSQL, for
// cmd/server and the acceptance tests alike.
package serverwire

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/keys/pgkeys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clientrecord/clientpg"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalpg"
	"newmill-platform/internal/modules/portal/portalwire"
	"newmill-platform/internal/modules/scheduling/availpg"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
	"newmill-platform/internal/modules/telehealth/turnrelay"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/tenants/pgtenants"
	coremigrations "newmill-platform/server/migrations"
)

// DataDeps builds the clinic data services (client record and scheduling)
// over PostgreSQL, and the relay for the care-team outbox. It is kept for
// the seed and acceptance code; the server builds them through its modules.
func DataDeps(pool *pgxpool.Pool, fieldKey []byte) (server.DataDeps, *audit.Relay, error) {
	deps := server.Deps{}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps}
	for _, m := range []module.Module{ClientRecordModule(), SchedulingModule()} {
		if err := m.Data(c); err != nil {
			return server.DataDeps{}, nil, err
		}
	}
	return deps.Data, audit.NewRelay(pgstore.New(pool)), nil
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

// DepsFor builds the core's dependencies over pool, then runs each module's
// Data hook in order. A module not in mods is not wired.
func DepsFor(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger, mods []module.Module) (server.Deps, error) {
	if err := module.Check(coremigrations.FS, mods); err != nil {
		return server.Deps{}, errors.New("module assembly")
	}
	registry := settings.NewRegistry()
	for _, defs := range module.Settings(mods) {
		if err := registry.Register(defs...); err != nil {
			return server.Deps{}, errors.New("module settings")
		}
	}
	rp, err := keys.NewRelyingParty(KeyRPID, []string{KeyOrigin})
	if err != nil {
		return server.Deps{}, errors.New("security key relying party")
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
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps, Settings: set}
	for _, m := range mods {
		if m.Data == nil {
			continue
		}
		if err := m.Data(c); err != nil {
			return server.Deps{}, err
		}
	}
	return deps, nil
}

// Portal builds the portal over pool: its staff routes, for
// server.Deps.Data.Modules, and the handler of its own public listener.
// Telehealth's staff routes and video page ride along with it. deps is the
// server's dependencies as the build's modules made them: PortalModule
// Requires clientrecord and scheduling, so their services are there, and
// the portal reuses them and the build's settings (with its locks) rather
// than building its own. publicBaseURL is that listener's address as people
// reach it; links carry it. relay, when not nil, is the video visits' TURN
// relay.
//
// The module registry has no hook for a second listener or for the
// environment that turns it on (NEWMILL_PORTAL_ADDR), so cmd/server still
// calls this itself when the portal is on, and the portal's staff routes
// stay off when it is not.
func Portal(pool *pgxpool.Pool, deps *server.Deps, publicBaseURL string, relay *turnrelay.Relay, field *fieldweb.Field, resident *residentweb.Portal) ([]server.ModuleRoute, http.Handler, error) {
	if deps == nil || deps.Settings == nil || deps.Data.Clients == nil || deps.Data.Schedule == nil {
		return nil, nil, errors.New("portal needs the clientrecord and scheduling modules")
	}
	locks := deps.Settings.Locks
	writer := audit.NewWriter(pgstore.New(pool))
	clientStore, err := clientpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("client store")
	}
	store, err := portalpg.New(pool, deps.FieldKey)
	if err != nil {
		return nil, nil, errors.New("portal store")
	}
	hours, err := availpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("opening hours")
	}
	appts, err := schedpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("appointment store")
	}
	catalog, err := catalogpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("appointment catalog")
	}
	finder, err := slots.New(hours, appts)
	if err != nil {
		return nil, nil, errors.New("slots")
	}
	built, err := portalwire.Build(portalwire.Inputs{
		Store: store, Clients: deps.Data.Clients, ClientStore: clientStore, Writer: writer,
		Settings:      deps.Settings,
		PublicBaseURL: publicBaseURL,
		Openings:      portalwire.Openings{Staff: pgusers.New(pool), Catalog: catalog, Slots: finder},
		Booker:        portalwire.Booker{Schedule: deps.Data.Schedule},
	})
	if err != nil {
		return nil, nil, errors.New("portal")
	}
	teleRoutes, teleSection, err := Telehealth(pool, appts, publicBaseURL, locks, relay)
	if err != nil {
		return nil, nil, errors.New("telehealth")
	}
	if err := built.Public.Mount(teleSection); err != nil {
		return nil, nil, errors.New("telehealth page")
	}
	routes := make([]server.ModuleRoute, 0, len(built.Routes))
	for _, r := range built.Routes {
		routes = append(routes, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	for _, r := range teleRoutes {
		routes = append(routes, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	if field != nil {
		if err := built.Public.Mount(field.Section()); err != nil {
			return nil, nil, errors.New("field pages")
		}
	}
	if resident != nil {
		if err := built.Public.Mount(resident.Section()); err != nil {
			return nil, nil, errors.New("resident pages")
		}
	}
	return routes, built.Public, nil
}

// PortalSampleForm puts the synthetic "SYNTH Sample intake" form in the
// clinic of a, an admin, through the portal's service (audited), once:
// running it again changes nothing. Clinical layer (plan v2): intake, moves
// there; wording left as is.
func PortalSampleForm(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, a authz.Actor) error {
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return errors.New("module settings")
		}
	}
	store, err := portalpg.New(pool, fieldKey)
	if err != nil {
		return errors.New("portal store")
	}
	clientStore, err := clientpg.New(pool)
	if err != nil {
		return errors.New("client store")
	}
	svc, err := portal.NewService(portal.Config{
		Store: store, BirthDates: portalwire.BirthDates{Clients: clientStore}, Gate: portal.RoleGate{},
		Writer: audit.NewWriter(pgstore.New(pool)), Settings: &settings.Settings{Registry: registry, Store: pgsettings.New(pool)},
	})
	if err != nil {
		return errors.New("portal service")
	}
	if _, err := svc.EnsureForm(ctx, a, portalfixtures.SampleForm(a.TenantID, time.Now())); err != nil {
		return errors.New("sample form")
	}
	return nil
}

// The scheduling catalog gives a system job each clinician's time zone.
var _ schedsvc.Zones = (*catalogpg.Store)(nil)

// Jobs is every module's periodic background job. A module adds its own
// line here; it may use the concrete services in deps.Data (for example
// deps.Data.Clients, deps.Data.Schedule) and build its own stores over pool.
func Jobs(pool *pgxpool.Pool, deps server.Deps) []server.Job { return JobsFor(pool, deps, All()) }

// JobsFor is the core's own jobs and each module's in mods.
func JobsFor(pool *pgxpool.Pool, deps server.Deps, mods []module.Module) []server.Job {
	var jobs []server.Job
	c := &module.Context{Pool: pool, FieldKey: deps.FieldKey, Deps: &deps, Settings: deps.Settings}
	for _, m := range mods {
		if m.Jobs != nil {
			jobs = append(jobs, m.Jobs(c)...)
		}
	}
	if deps.Data.Files != nil {
		jobs = append(jobs, uploadSweep(deps.Data.Files))
	}
	return jobs
}
