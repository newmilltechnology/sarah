package serverwire

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/videovisits"
	"newmill-platform/internal/modules/videovisits/turnrelay"
	"newmill-platform/internal/modules/videovisits/visitpg"
	"newmill-platform/internal/modules/videovisits/visitsvc"
	"newmill-platform/internal/modules/videovisits/visitweb"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/tenancy"
)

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
		HostID:    a.ClinicianID,
		GuestRef:  a.ClientRef,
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
var clinicalVideoWords = videovisits.Words{Host: "clinician"}

// portalShell draws visitweb's page in the portal's clinic-facing frame.
func portalShell(w http.ResponseWriter, status int, title string, main template.HTML, scripts []string) error {
	return portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: main, Scripts: scripts})
}

// Telehealth builds the video visits over pool: the clinician's staff routes
// (patterns and handlers, for server.Deps.Data.Modules) and the client's
// page, a section for the portal's public listener. appts is the Scheduling
// store; publicBaseURL is the portal listener's address as clients reach it;
// locks are the build's locked settings. Both sides share one signaling hub.
func Telehealth(pool tenancy.Pool, appts appointmentGetter, publicBaseURL string, locks settings.Locks, relay *turnrelay.Relay) ([]visitweb.StaffRoute, portalweb.Section, error) {
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return nil, portalweb.Section{}, errors.New("module settings")
		}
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
	set := &settings.Settings{Registry: registry, Store: pgsettings.New(pool), Locks: locks}
	svc, err := visitsvc.New(store, telehealthAppointments{store: appts}, g, writer, set, videovisits.P2PProvider{}, time.Now)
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
		src := func(id string, role videovisits.Role) []visitweb.ICEServer {
			c := relay.For(id, string(role))
			return []visitweb.ICEServer{{URLs: c.URLs, Username: c.Username, Credential: c.Credential}}
		}
		public.SetICE(src)
		staff.SetICE(src)
	}
	return staff.Routes(), portalweb.Section{Prefix: visitweb.Prefix, Handler: public, Policy: telehealthPolicy}, nil
}
