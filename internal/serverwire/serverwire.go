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
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/build"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/careteam/pgcareteam"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/keys/pgkeys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/clientrecord/clientpg"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/clientrecord/notes/notespg"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalpg"
	"newmill-platform/internal/modules/portal/portalwire"
	"newmill-platform/internal/modules/progressnotes"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/scheduling/availpg"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
	"newmill-platform/internal/modules/telehealth"
	"newmill-platform/internal/modules/telehealth/turnrelay"
	"newmill-platform/internal/notify/reminderjob"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/tenants/pgtenants"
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

// The security-key relying party. The Wails window's page origin is
// http://wails.localhost; the packaged build's origin was checked for the
// installer (packaging/windows) and is the same.
const (
	KeyRPID   = "wails.localhost"
	KeyOrigin = "http://wails.localhost"
)

// Deps builds every server dependency over pool: identity, sessions, the
// audit chain, switches, security keys and the data services. logger may be
// nil.
func Deps(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger) (server.Deps, error) {
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return server.Deps{}, errors.New("module settings")
		}
	}
	rp, err := keys.NewRelyingParty(KeyRPID, []string{KeyOrigin})
	if err != nil {
		return server.Deps{}, errors.New("security key relying party")
	}
	data, relay, err := DataDeps(pool, fieldKey)
	if err != nil {
		return server.Deps{}, err
	}
	set := &settings.Settings{Registry: registry, Store: pgsettings.New(pool)}
	userStore := pgusers.New(pool)
	// The server runs at the clinic, so its local zone is the clinic's.
	data.Estimates, err = Estimates(pool, data.Clients, data.Schedule, set, userStore, time.Local)
	if err != nil {
		return server.Deps{}, err
	}
	propertyRoutes, propertyKinds, err := Property(pool, fieldKey, set)
	if err != nil {
		return server.Deps{}, err
	}
	data.Modules = append(data.Modules, propertyRoutes...)
	data.Uploads = append(data.Uploads, propertyKinds...)
	return server.Deps{
		Users:        userStore,
		Sessions:     session.NewManager(pgsession.New(pool), time.Now),
		Audit:        audit.NewWriter(pgstore.New(pool)),
		Tenants:      pgtenants.New(pool),
		FieldKey:     fieldKey,
		Clock:        time.Now,
		Log:          logger,
		Keys:         pgkeys.New(pool),
		RelyingParty: rp,
		Data:         data,
		Relay:        relay,
		Settings:     set,
	}, nil
}

// ModuleSettings is every module's settings declarations. A module adds its
// own line here: modules.<name>.Settings().
func ModuleSettings() [][]settings.Def {
	return [][]settings.Def{
		reminders.Settings(),
		payments.Settings(),
		claims.Settings(),
		telehealth.Settings(),
		progressnotes.Settings(),
		estimates.Settings(),
		portal.Settings(),
		property.Settings(),
	}
}

// Portal builds the client portal over pool: its staff routes, for
// server.Deps.Data.Modules, and the handler of its own public listener.
// Telehealth's clinician routes and client video page ride along with it.
// publicBaseURL is that listener's address as clients reach it; links carry
// it. locks are the build's locked settings; relay, when not nil, is the
// video visits' TURN relay.
func Portal(pool *pgxpool.Pool, fieldKey []byte, publicBaseURL string, locks settings.Locks, relay *turnrelay.Relay, field *fieldweb.Field, resident *residentweb.Portal) ([]server.ModuleRoute, http.Handler, error) {
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return nil, nil, errors.New("module settings")
		}
	}
	writer := audit.NewWriter(pgstore.New(pool))
	clientStore, err := clientpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("client store")
	}
	clients, err := clientsvc.New(clientStore, pgpolicy.New(pool), writer)
	if err != nil {
		return nil, nil, errors.New("client service")
	}
	store, err := portalpg.New(pool, fieldKey)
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
	sched, err := schedsvc.New(appts, pgpolicy.New(pool), writer, clients, time.Now)
	if err != nil {
		return nil, nil, errors.New("schedule service")
	}
	built, err := portalwire.Build(portalwire.Inputs{
		Store: store, Clients: clients, ClientStore: clientStore, Writer: writer,
		Settings:      &settings.Settings{Registry: registry, Store: pgsettings.New(pool), Locks: locks},
		PublicBaseURL: publicBaseURL,
		Openings:      portalwire.Openings{Staff: pgusers.New(pool), Catalog: catalog, Slots: finder},
		Booker:        portalwire.Booker{Schedule: sched},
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
// running it again changes nothing.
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
func Jobs(pool *pgxpool.Pool, deps server.Deps) []server.Job {
	jobs := []server.Job{
		reminderjob.Job(pool, deps),
	}
	if deps.Data.Files != nil {
		jobs = append(jobs, uploadSweep(deps.Data.Files))
	}
	if deps.Build == build.Property {
		jobs = append(jobs, PropertyRentJob(pool, deps))
		jobs = append(jobs, PropertyEraseJob(pool, deps))
		jobs = append(jobs, PropertySendJob(pool, deps))
	}
	return jobs
}
