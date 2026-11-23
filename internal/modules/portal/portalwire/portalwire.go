// Package portalwire joins the portal to the rest of the server: adapters
// from the Client Record module's public interfaces to the small interfaces
// the portal asks through, and Build, which makes the portal's Service, its
// staff routes and its public pages over PostgreSQL. The portal package
// itself never imports another module.
package portalwire

import (
	"context"
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalapi"
	"newmill-platform/internal/modules/portal/portalpages"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// Clients answers the role gate's questions through the Client Record
// module's Reader, as the staff member asking: the Reader checks and audits
// the read in the core, so a client the staff member may not see is never
// confirmed to exist.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Clients struct {
	Reader clientapi.Reader
}

var _ portal.ClientAccess = Clients{}

// notFound reports an error that means "no such client for this actor".
func notFound(err error) bool {
	if errors.Is(err, clientapi.ErrNotFound) {
		return true
	}
	var ce *phiguard.ClientError
	if errors.As(err, &ce) {
		return ce.Code == phiguard.ErrNotFound || ce.Code == phiguard.ErrForbidden
	}
	return false
}

// ClientVisible implements portal.ClientAccess.
func (c Clients) ClientVisible(ctx context.Context, a authz.Actor, clientID string) (bool, error) {
	if c.Reader == nil {
		return false, nil
	}
	_, err := c.Reader.GetClientSummary(ctx, a.TenantID, a, clientID)
	switch {
	case err == nil:
		return true, nil
	case notFound(err):
		return false, nil
	default:
		return false, err
	}
}

// OnCareTeam implements portal.ClientAccess.
func (c Clients) OnCareTeam(ctx context.Context, a authz.Actor, clientID string) (bool, error) {
	if c.Reader == nil {
		return false, nil
	}
	ok, err := c.Reader.IsOnCareTeam(ctx, a.TenantID, a, a.UserID, clientID)
	switch {
	case err == nil:
		return ok, nil
	case notFound(err):
		return false, nil
	default:
		return false, err
	}
}

// ClientGetter is the Client Record store's read of one client (clientsvc.Store).
// Clinical layer (plan v2): intake, moves there; wording left as is.
type ClientGetter interface {
	Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error)
}

// BirthDates gives the portal the date of birth on file. The client filling
// in a form has no staff session, so this reads the record's store directly
// for the one date; the portal audits the check itself.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type BirthDates struct {
	Clients ClientGetter
}

var _ portal.BirthDates = BirthDates{}

// BirthDate implements portal.BirthDates.
func (b BirthDates) BirthDate(ctx context.Context, tenantID, clientID string) (time.Time, error) {
	if b.Clients == nil {
		return time.Time{}, errors.New("portalwire: no client store")
	}
	c, ok, err := b.Clients.Get(ctx, tenantID, clientID)
	if err != nil {
		return time.Time{}, err
	}
	if !ok {
		return time.Time{}, nil
	}
	return c.DateOfBirth, nil
}

// Inputs is what Build needs. Store, Clients, ClientStore, Writer and
// Settings are required.
type Inputs struct {
	Store       portal.Store
	Clients     clientapi.Reader
	ClientStore ClientGetter
	Writer      *audit.Writer
	Settings    *settings.Settings
	Clock       func() time.Time
	// PublicBaseURL is the portal listener's address as clients reach it,
	// when Listener is nil.
	PublicBaseURL string
	// Listener, when set, tells the staff routes whether the public
	// listener runs and where; see portalapi.Config.
	Listener *portalapi.Listener
	// Openings and Booker serve self-booking; with Openings nil the
	// booking pages are not mounted, with Booker nil no request is
	// confirmed.
	Openings portal.Openings
	Booker   portal.Booker
}

// Built is the portal, ready to serve.
type Built struct {
	Service *portal.Service
	// Purposes is the link purpose registry, intake registered. Other
	// modules register theirs before it is frozen; freeze it before Public
	// serves.
	Purposes *portal.Purposes
	// Routes are the staff routes, for the core server to mount.
	Routes []portalapi.Route
	// Public is the portal's own listener's handler.
	Public *portalweb.Server
}

// Build makes the portal's Service, its purpose registry with intake in
// it, its staff routes and its public pages (the link pages, and booking
// when Openings is set).
func Build(in Inputs) (Built, error) {
	purposes := portal.NewPurposes()
	svc, err := portal.NewService(portal.Config{
		Store: in.Store, BirthDates: BirthDates{Clients: in.ClientStore},
		Gate: portal.RoleGate{Clients: Clients{Reader: in.Clients}}, Writer: in.Writer,
		Clock: in.Clock, Settings: in.Settings, Booker: in.Booker, Purposes: purposes,
	})
	if err != nil {
		return Built{}, err
	}
	if in.Clients == nil || in.ClientStore == nil {
		return Built{}, errors.New("portalwire: the client reader and store are required")
	}
	public := portalweb.NewServer(in.Clock)
	sections, err := portalpages.IntakeSections(svc, purposes, in.Clock)
	if err != nil {
		return Built{}, err
	}
	for _, sec := range sections {
		if err := public.Mount(sec); err != nil {
			return Built{}, err
		}
	}
	if in.Openings != nil {
		if err := public.Mount(portalpages.BookSection(svc, in.Openings, in.Clock)); err != nil {
			return Built{}, err
		}
	}
	return Built{
		Service:  svc,
		Purposes: purposes,
		Routes: portalapi.Routes(svc, portalapi.Config{PublicBaseURL: in.PublicBaseURL, Listener: in.Listener,
			Purposes: purposes}),
		Public: public,
	}, nil
}

var _ http.Handler = (*portalweb.Server)(nil)
