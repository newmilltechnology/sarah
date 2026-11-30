// Package videovisits is the video visits module's wiring: the visit
// service and pages for the portal listener, and the TURN relay a
// deployment runs for them.
package videovisits

import (
	"context"
	"errors"
	"html/template"
	"net"
	"net/http"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedpg"
	videovisitsm "newmill-platform/internal/modules/videovisits"
	telemigrations "newmill-platform/internal/modules/videovisits/migrations"
	"newmill-platform/internal/modules/videovisits/turnrelay"
	"newmill-platform/internal/modules/videovisits/visitpg"
	"newmill-platform/internal/modules/videovisits/visitsvc"
	"newmill-platform/internal/modules/videovisits/visitweb"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
	portalw "newmill-platform/internal/wire/portal"
	"newmill-platform/internal/wire/wireutil"
)

// Module is video visits, a neutral module: a host meets a guest on video
// for a scheduled appointment. The clinical layer gives it its words (see
// clinicalVideoWords). Its pages and their staff routes ride on the
// portal listener: its Data hook hands them to the portal as a
// contribution (portal.Pages), which the portal's Start hook calls when
// the listener is on. A build without the portal never calls it.
func Module() module.Module {
	return module.Module{Name: "videovisits", Requires: []string{"scheduling"}, Migrations: telemigrations.FS,
		Settings: videovisitsm.Settings, Data: func(c *module.Context) error {
			return portalw.Provide(c, portalw.ServicePagesVideoVisits, pages)
		}}
}

// pages is the video visits' part of the portal listener: it starts the
// TURN relay when one is configured (refusing a half-set or malformed
// one, which stops the server's start), and builds the visit page and
// the clinician's staff routes.
func pages(ctx context.Context, c *module.Context, in portalw.PagesIn) (portalw.PagesOut, error) {
	relay, err := StartTurn(ctx, c.Env)
	if err != nil {
		return portalw.PagesOut{}, errors.New("turn relay")
	}
	appts, err := schedpg.New(c.Pool)
	if err != nil {
		return portalw.PagesOut{}, errors.New("appointment store")
	}
	staff, section, err := Telehealth(c.Pool, appts, in.PublicBaseURL, c.Settings, relay)
	if err != nil {
		return portalw.PagesOut{}, errors.New("telehealth")
	}
	routes := make([]server.ModuleRoute, 0, len(staff))
	for _, r := range staff {
		routes = append(routes, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	return portalw.PagesOut{Sections: []portalweb.Section{section}, Routes: routes}, nil
}

// appointmentGetter is the one Scheduling store method video visits need.
// schedpg.Store and schedsvc.MemoryStore both have it.
type appointmentGetter interface {
	Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error)
}

// telehealthAppointments lets the video visit service read Scheduling's
// appointments without the video visits module importing Scheduling. It
// passes ids and times through, the clinician as the host and the client as
// the guest; an appointment counts as bookable
// for a video visit only while it is booked or confirmed.
type telehealthAppointments struct {
	store appointmentGetter
}

var (
	_ visitsvc.AppointmentReader = telehealthAppointments{}
	_ appointmentGetter          = (*schedpg.Store)(nil)
)

// Appointment implements visitsvc.AppointmentReader.
func (t telehealthAppointments) Appointment(ctx context.Context, tenantID, apptID string) (visitsvc.Appointment, bool, error) {
	a, ok, err := t.store.Get(ctx, tenantID, apptID)
	if err != nil || !ok {
		return visitsvc.Appointment{}, false, err
	}
	return visitsvc.Appointment{
		ID:        a.ID,
		TenantID:  a.TenantID,
		HostID:    a.StaffID,
		GuestRef:  a.CustomerRef,
		Start:     a.Start,
		End:       a.End,
		Bookable:  a.Status == scheduling.Booked || a.Status == scheduling.Confirmed,
		Synthetic: a.Synthetic,
	}, true, nil
}

// telehealthPolicy is what the client's video page may do in the browser:
// its own script, its own fetch and event stream, the camera and the
// microphone. ICE candidates come in bursts, so its rate is higher.
var telehealthPolicy = portalweb.Policy{
	ScriptSelf: true, ConnectSelf: true, Camera: true, Microphone: true,
	RatePerMinutePerIP: visitweb.RatePerMinutePerIP,
}

// clinicalVideoWords are the clinical layer's words for a video visit: the
// host is the clinician. They move to the clinical layer when it exists.
var clinicalVideoWords = videovisitsm.Words{Host: "clinician"}

// portalShell draws visitweb's page in the portal's clinic-facing frame.
func portalShell(w http.ResponseWriter, status int, title string, main template.HTML, scripts []string) error {
	return portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: main, Scripts: scripts})
}

// Telehealth builds the video visits over pool: the clinician's staff
// routes (patterns and handlers, for server.Deps.Data.Modules) and the
// client's page, a section for the portal's public listener. appts is the
// Scheduling store; publicBaseURL is the portal listener's address as
// clients reach it; set is the build's settings, locks included. Both
// sides share one signaling hub.
func Telehealth(pool tenancy.Pool, appts appointmentGetter, publicBaseURL string, set *settings.Settings, relay *turnrelay.Relay) ([]visitweb.StaffRoute, portalweb.Section, error) {
	if set == nil {
		return nil, portalweb.Section{}, errors.New("telehealth needs settings")
	}
	writer := audit.NewWriter(pgstore.New(pool))
	g, err := guard.New(pgpolicy.New(pool), writer, "server")
	if err != nil {
		return nil, portalweb.Section{}, errors.New("telehealth guard")
	}
	store, err := visitpg.New(pool)
	if err != nil {
		return nil, portalweb.Section{}, errors.New("telehealth store")
	}
	svc, err := visitsvc.New(store, telehealthAppointments{store: appts}, g, writer, set, videovisitsm.P2PProvider{}, time.Now)
	if err != nil {
		return nil, portalweb.Section{}, errors.New("telehealth service")
	}
	hub := visitweb.NewHub()
	// The relay, when the server runs one, is handed to both sides below.
	public, err := visitweb.New(svc, store, hub, portalShell, nil, time.Now)
	if err != nil {
		return nil, portalweb.Section{}, errors.New("telehealth page")
	}
	staff, err := visitweb.NewStaff(svc, store, hub, publicBaseURL, nil)
	if err != nil {
		return nil, portalweb.Section{}, errors.New("telehealth staff routes")
	}
	public.SetWords(clinicalVideoWords)
	if relay != nil {
		src := func(id string, role videovisitsm.Role) []visitweb.ICEServer {
			c := relay.For(id, string(role))
			return []visitweb.ICEServer{{URLs: c.URLs, Username: c.Username, Credential: c.Credential}}
		}
		public.SetICE(src)
		staff.SetICE(src)
	}
	return staff.Routes(), portalweb.Section{Prefix: visitweb.Prefix, Handler: public, Policy: telehealthPolicy}, nil
}

// The video visits' TURN relay runs only when all three of its settings
// are set; there are no defaults (the real values are a deployment
// decision for Nicky). Its keys are the server's legacy names, read
// through the module context's Env allow-list.

// ErrTurnConfig names the settings, never their values.
var ErrTurnConfig = errors.New("turn relay: NEWMILL_TURN_LISTEN, NEWMILL_TURN_PUBLIC_IP and NEWMILL_TURN_PORTS must all be set and valid, or none")

// TurnConfig reads the relay's settings: nil when none is set, an error
// when only some are or one is malformed. env reads the server's
// configuration.
func TurnConfig(env func(key string) string) (*turnrelay.Config, error) {
	if env == nil {
		return nil, nil
	}
	listen, ip, ports := env(wireutil.EnvTurnListen), env(wireutil.EnvTurnPublicIP), env(wireutil.EnvTurnPorts)
	if listen == "" && ip == "" && ports == "" {
		return nil, nil
	}
	if listen == "" || ip == "" || ports == "" {
		return nil, ErrTurnConfig
	}
	lo, hi, err := turnrelay.ParsePorts(ports)
	if err != nil {
		return nil, ErrTurnConfig
	}
	cfg := turnrelay.Config{Listen: listen, PublicIP: net.ParseIP(ip), PortMin: lo, PortMax: hi}
	if cfg.PublicIP == nil || cfg.Validate() != nil {
		return nil, ErrTurnConfig
	}
	return &cfg, nil
}

// StartTurn starts the relay when it is configured; it stops when ctx
// ends. With nothing configured it starts nothing and answers nil.
func StartTurn(ctx context.Context, env func(key string) string) (*turnrelay.Relay, error) {
	cfg, err := TurnConfig(env)
	if err != nil || cfg == nil {
		return nil, err
	}
	r, err := turnrelay.Start(ctx, *cfg)
	if err != nil {
		return nil, errors.New("turn relay: could not start")
	}
	go func() {
		<-ctx.Done()
		_ = r.Close()
	}()
	return r, nil
}
