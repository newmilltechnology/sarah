// Package portal is the portal module's wiring: the portal's service, its
// link purpose registry, its staff routes, and its public listener —
// built and served from the module's Start hook, so a build without the
// portal module links none of it.
//
// The portal's Data hook builds the portal's service, its link purpose
// registry and its staff routes, and mounts the routes whether or not the
// public listener runs; making a link while it is off answers 503
// {"error":"portal_off"}. The public listener stays off unless
// NEWMILL_PORTAL_ADDR is set (127.0.0.1 only), read through the module
// context's Env; the Jobs hook freezes the registry, and the Start hook
// readies the listener, mounts the video visit, field and resident pages
// on it, and serves it in its own goroutine until the server's context
// ends.
package portal

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	portalm "newmill-platform/internal/modules/portal"
	portalmigrations "newmill-platform/internal/modules/portal/migrations"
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
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/wire/property"
	"newmill-platform/internal/wire/videovisits"
	"newmill-platform/internal/wire/wireutil"
)

// servicePortalWired is the portal's own wiring, for its Start hook.
const servicePortalWired = "portal.wired"

// portalWired is what the Data hook built, kept for the public listener.
type portalWired struct {
	built    portalwire.Built
	listener *portalapi.Listener
}

// Module is the portal: the public pages frame, booking requests and
// (until plan v2 moves them to the clinical layer) intake forms: its
// tables and settings, with its hooks. Data builds the portal's service
// and link purpose registry from the services customers and scheduling
// published, and mounts its staff routes whether or not the public
// listener runs; its Jobs hook freezes the registry; its Start hook
// readies the public listener when NEWMILL_PORTAL_ADDR is set.
func Module() module.Module {
	return module.Module{Name: "portal", Requires: []string{"customers", "scheduling"}, Migrations: portalmigrations.FS, Settings: portalm.Settings,
		Data: data, Jobs: jobs, Start: start}
}

// data is the portal module's Data hook. It takes the client, schedule
// and appointment-type services customers and scheduling published, as
// later modules do, rather than building its own.
func data(c *module.Context) error {
	clients, okC := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	sched, okS := module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
	catalog, okT := module.Get[*catalogpg.Store](c, schedapi.ServiceBookableTypes)
	if !okC || !okS || !okT {
		return errors.New("portal needs the customers and scheduling modules")
	}
	if c.Settings == nil {
		return errors.New("portal needs settings")
	}
	clientStore, err := custpg.New(c.Pool)
	if err != nil {
		return errors.New("client store")
	}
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
		Store: store, Clients: clients, ClientStore: clientStore, Writer: audit.NewWriter(pgstore.New(c.Pool)),
		Settings: c.Settings,
		Listener: listener,
		Openings: portalwire.Openings{Staff: pgusers.New(c.Pool), Catalog: catalog, Slots: finder},
		Booker:   portalwire.Booker{Schedule: sched},
	})
	if err != nil {
		return errors.New("portal")
	}
	if c.Provide(wireutil.ServicePortalPurposes, built.Purposes) != nil ||
		c.Provide(servicePortalWired, &portalWired{built: built, listener: listener}) != nil {
		return errors.New("portal services")
	}
	for _, r := range built.Routes {
		c.Deps.Data.Modules = append(c.Deps.Data.Modules, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	return nil
}

// jobs freezes the link purposes: every module's Data hook has run.
func jobs(c *module.Context) []server.Job {
	if ps, ok := module.Get[*portalm.Purposes](c, wireutil.ServicePortalPurposes); ok {
		ps.Freeze()
	}
	return nil
}

// start readies the portal's own public listener when NEWMILL_PORTAL_ADDR
// is set and serves it until ctx ends. It refuses (and serves nothing)
// when the address is not a 127.0.0.1 host:port, when the TURN relay the
// video visits need is misconfigured, when the video visits' pages will
// not build, and in a property build when the field or resident pages
// will not build; the staff listener goes on.
func start(ctx context.Context, c *module.Context) {
	pw, ok := module.Get[*portalWired](c, servicePortalWired)
	if !ok {
		return // portal not wired: nothing to serve
	}
	addr := c.Env(wireutil.EnvPortalAddr)
	if addr == "" {
		return
	}
	if !portalAddrOK(addr) {
		refuse(c, "portal_addr")
		return
	}
	relay, err := videovisits.StartTurn(ctx, c.Env)
	if err != nil {
		refuse(c, "turn_relay")
		return
	}
	// Field workers and residents sign in on the portal only in a property build.
	var field *fieldweb.Field
	var resident *residentweb.Portal
	if c.Deps.Build == build.Property {
		field, err = property.Field(c.Pool, c.FieldKey, c.Deps.Data.Files, c.Server.ClinicID, c.Settings)
		if err != nil {
			refuse(c, "field_pages")
			return
		}
		resident, err = property.Resident(c.Pool, c.FieldKey, c.Server.ClinicID, c.Server.DataDir, c.Settings)
		if err != nil {
			refuse(c, "resident_pages")
			return
		}
	}
	routes, public, err := ready(c, pw, "https://"+addr, relay, field, resident)
	if err != nil {
		refuse(c, "portal")
		return
	}
	c.Deps.Data.Modules = append(c.Deps.Data.Modules, routes...)
	srv := &http.Server{
		Addr:              addr,
		Handler:           public,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	fmt.Printf("portal listening on %s\n", srv.Addr)
	go serve(ctx, srv, c.Server.CertsDir)
}

// ready freezes the link purposes, tells the staff routes links can be
// made and where people reach them (publicBaseURL), and returns the
// listener's handler with the video visit, field and resident pages
// mounted on it, and the routes that ride along with the listener
// (telehealth's) for server.Deps.Data.Modules. relay, when not nil, is
// the video visits' TURN relay.
func ready(c *module.Context, pw *portalWired, publicBaseURL string, relay *turnrelay.Relay, field *fieldweb.Field, resident *residentweb.Portal) ([]server.ModuleRoute, http.Handler, error) {
	if c == nil || c.Deps == nil || c.Settings == nil {
		return nil, nil, errors.New("portal needs the wired modules")
	}
	pw.built.Purposes.Freeze()
	appts, err := schedpg.New(c.Pool)
	if err != nil {
		return nil, nil, errors.New("appointment store")
	}
	teleRoutes, teleSection, err := videovisits.Telehealth(c.Pool, appts, publicBaseURL, c.Settings, relay)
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
	if resident != nil {
		if err := public.Mount(resident.Section()); err != nil {
			return nil, nil, errors.New("resident pages")
		}
	}
	routes := make([]server.ModuleRoute, 0, len(teleRoutes))
	for _, r := range teleRoutes {
		routes = append(routes, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	pw.listener.Start(publicBaseURL)
	return routes, public, nil
}

// portalAddrOK reports whether addr is a host:port a portal listener may
// bind: only 127.0.0.1, as the staff listener's address must be, until a
// host is chosen.
func portalAddrOK(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && host == "127.0.0.1"
}

// refuse logs a refusal with the core's allow-listed keys only: the code
// names the part, never a value.
func refuse(c *module.Context, code string) {
	if c.Deps != nil && c.Deps.Log != nil {
		c.Deps.Log.Error("portal listener", "action", "portal_listener", "outcome", "refused", "code", code)
	}
}

// serve serves the portal listener until ctx ends. A failure stops the
// portal only; the staff listener goes on.
func serve(ctx context.Context, srv *http.Server, certs string) {
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	_ = srv.ListenAndServeTLS(filepath.Join(certs, "cert.pem"), filepath.Join(certs, "key.pem"))
}

// PortalSampleForm puts the synthetic "SYNTH Sample intake" form in the
// clinic of a, an admin, through the portal's service (audited), once:
// running it again changes nothing. Clinical layer (plan v2): intake,
// moves there; wording left as is. mods names the build's modules so its
// settings declarations are all registered.
func PortalSampleForm(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, a authz.Actor, mods []module.Module) error {
	registry := settings.NewRegistry()
	for _, defs := range module.Settings(mods) {
		if err := registry.Register(defs...); err != nil {
			return errors.New("module settings")
		}
	}
	store, err := portalpg.New(pool, fieldKey)
	if err != nil {
		return errors.New("portal store")
	}
	clientStore, err := custpg.New(pool)
	if err != nil {
		return errors.New("client store")
	}
	svc, err := portalm.NewService(portalm.Config{
		Store: store, BirthDates: portalwire.BirthDates{Clients: clientStore}, Gate: portalm.RoleGate{},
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
