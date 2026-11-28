package serverwire

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clinical/clinicalapi"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalapi"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalpg"
	"newmill-platform/internal/modules/portal/portalwire"
	"newmill-platform/internal/modules/scheduling/availpg"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
	"newmill-platform/internal/modules/videovisits/turnrelay"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
)

// The portal's wiring (Work Order 000202, link purposes).
//
// The portal module's Data hook builds the portal's service, its link
// purpose registry and its staff routes, and mounts the routes whether or
// not the public listener runs; making a link while it is off answers 503
// {"error":"portal_off"}. The public listener stays cmd/server's, off unless
// NEWMILL_PORTAL_ADDR is set (127.0.0.1 only); Wired.Portal freezes the
// registry and turns links on before it serves. The Jobs hook, which runs
// after every module's Data hook, freezes the registry too, so it is closed
// even with the listener off.

// ServicePortalPurposes is the link purpose registry (*portal.Purposes): a
// module after the portal registers its own purposes in its Data hook,
// through module.Get[*portal.Purposes](c, ServicePortalPurposes).
const ServicePortalPurposes = "portal.purposes"

// servicePortalWired is the portal's own wiring, for Wired.Portal.
const servicePortalWired = "portal.wired"

// portalWired is what the Data hook built, kept for the public listener.
type portalWired struct {
	built    portalwire.Built
	listener *portalapi.Listener
}

// PortalModuleWired is PortalModule with its hooks: Data builds the portal
// and its link purposes and mounts its staff routes; Jobs freezes the
// purposes.
func PortalModuleWired() module.Module {
	m := PortalModule()
	m.Data = portalData
	m.Jobs = func(c *module.Context) []server.Job {
		if ps, ok := module.Get[*portal.Purposes](c, ServicePortalPurposes); ok {
			ps.Freeze()
		}
		return nil
	}
	return m
}

// portalData is the portal module's Data hook. It takes the client,
// schedule and appointment-type services clientrecord and scheduling
// published, as later modules do, rather than building its own.
func portalData(c *module.Context) error {
	clients, okC := module.Get[*custsvc.Service](c, ServiceCustomers)
	sched, okS := module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
	catalog, okT := module.Get[*catalogpg.Store](c, schedapi.ServiceBookableTypes)
	if !okC || !okS || !okT {
		return errors.New("portal needs the clientrecord and scheduling modules")
	}
	if c.Settings == nil {
		return errors.New("portal needs settings")
	}
	// The clinical layer's care-team check, when it is in the build.
	team, _ := module.Get[clinicalapi.CareTeam](c, clinicalapi.ServiceCareTeamCheck)
	store, err := portalpg.New(c.Pool, c.FieldKey)
	if err != nil {
		return errors.New("portal store")
	}
	hours, err := availpg.New(c.Pool)
	if err != nil {
		return errors.New("opening hours")
	}
	appts, err := schedpg.New(c.Pool)
	if err != nil {
		return errors.New("appointment store")
	}
	finder, err := slots.New(hours, appts)
	if err != nil {
		return errors.New("slots")
	}
	listener := &portalapi.Listener{}
	built, err := portalwire.Build(portalwire.Inputs{
		Store: store, Clients: clients, Births: clients, CareTeam: team, Writer: audit.NewWriter(pgstore.New(c.Pool)),
		Settings: c.Settings,
		Listener: listener,
		Openings: portalwire.Openings{Staff: pgusers.New(c.Pool), Catalog: catalog, Slots: finder},
		Booker:   portalwire.Booker{Schedule: sched},
	})
	if err != nil {
		return errors.New("portal")
	}
	if c.Provide(ServicePortalPurposes, built.Purposes) != nil ||
		c.Provide(servicePortalWired, &portalWired{built: built, listener: listener}) != nil {
		return errors.New("portal services")
	}
	for _, r := range built.Routes {
		c.Deps.Data.Modules = append(c.Deps.Data.Modules, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	return nil
}

// Portal readies the portal's own public listener, which cmd/server starts
// when NEWMILL_PORTAL_ADDR is set: it freezes the link purposes, turns link
// making on, tells the staff routes links can be made and where people reach
// them (publicBaseURL), and returns the listener's handler with the video
// visit, field and customer pages mounted on it, and the routes that ride
// along with the listener (telehealth's staff routes) for server.Deps.Data.Modules.
// The portal's own staff routes are already mounted, by its Data hook. deps
// is the server's dependencies as cmd/server completed them; relay, when not
// nil, is the video visits' TURN relay; customer, when not nil, is the core's
// customer sign-in (internal/customerweb) for this build.
func (w *Wired) Portal(pool *pgxpool.Pool, deps *server.Deps, publicBaseURL string, relay *turnrelay.Relay, field *fieldweb.Field, customer *customerweb.Portal) ([]server.ModuleRoute, http.Handler, error) {
	if w == nil || deps == nil || deps.Settings == nil {
		return nil, nil, errors.New("portal needs the wired modules")
	}
	pw, ok := module.Get[*portalWired](w.ctx, servicePortalWired)
	if !ok {
		return nil, nil, errors.New("portal is not wired")
	}
	pw.built.Purposes.Freeze()
	appts, err := schedpg.New(pool)
	if err != nil {
		return nil, nil, errors.New("appointment store")
	}
	teleRoutes, teleSection, err := Telehealth(pool, appts, publicBaseURL, deps.Settings.Locks, relay)
	if err != nil {
		return nil, nil, errors.New("telehealth")
	}
	public := pw.built.Public
	if err := public.Mount(teleSection); err != nil {
		return nil, nil, errors.New("telehealth page")
	}
	if field != nil {
		if err := public.Mount(field.Section()); err != nil {
			return nil, nil, errors.New("field pages")
		}
	}
	if customer != nil {
		if err := public.Mount(customer.Section()); err != nil {
			return nil, nil, errors.New("customer pages")
		}
	}
	routes := make([]server.ModuleRoute, 0, len(teleRoutes))
	for _, r := range teleRoutes {
		routes = append(routes, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	pw.listener.Start(publicBaseURL)
	return routes, public, nil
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
	svc, err := portal.NewService(portal.Config{
		Store: store, BirthDates: noBirthDates{}, Gate: portal.RoleGate{},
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

// noBirthDates is the BirthDates of a portal service that checks no link
// (PortalSampleForm only puts a form): every check is refused.
type noBirthDates struct{}

func (noBirthDates) VerifyBirthDate(context.Context, string, string, time.Time) (bool, error) {
	return false, portal.ErrNoBirthDate
}
