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
	"newmill-platform/internal/modules/customers/custapi"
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
	Reader custapi.Reader
	// CareTeam is the clinical layer's care-team check; nil (no clinical
	// layer in the build) means nobody is on a care team.
	CareTeam CareTeam
}

// CareTeam is the clinical layer's care-team check (clinicalapi.CareTeam).
type CareTeam interface {
	IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, customerID string) (bool, error)
}

var _ portal.ClientAccess = Clients{}

// notFound reports an error that means "no such client for this actor".
func notFound(err error) bool {
	if errors.Is(err, custapi.ErrNotFound) {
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
	_, err := c.Reader.GetSummary(ctx, a.TenantID, a, clientID)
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
	if c.CareTeam == nil {
		return false, nil
	}
	ok, err := c.CareTeam.IsOnCareTeam(ctx, a.TenantID, a, a.UserID, clientID)
	switch {
	case err == nil:
		return ok, nil
	case notFound(err):
		return false, nil
	default:
		return false, err
	}
}

// BirthVerifier is the customers module's system check of a date of birth
// (custsvc.Service.VerifyBirthDate): it never returns the date on file.
type BirthVerifier interface {
	VerifyBirthDate(ctx context.Context, job authz.SystemJob, tenantID, customerID string, dob time.Time) (bool, error)
}

// BirthJob is the system job the portal checks a date of birth as.
var BirthJob = authz.SystemJob{Name: "portal"}

// BirthDates checks the date of birth a person gave through the customers
// module, as BirthJob. The person filling in a form has no staff session;
// the customers module audits the check, and the portal audits the try.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type BirthDates struct {
	Clients BirthVerifier
}

var _ portal.BirthDates = BirthDates{}

// VerifyBirthDate implements portal.BirthDates. A customer the customers
// module does not know, or one with no date on file, is portal.ErrNoBirthDate.
func (b BirthDates) VerifyBirthDate(ctx context.Context, tenantID, clientID string, given time.Time) (bool, error) {
	if b.Clients == nil {
		return false, errors.New("portalwire: no customers check")
	}
	ok, err := b.Clients.VerifyBirthDate(ctx, BirthJob, tenantID, clientID, given)
	if errors.Is(err, custapi.ErrNotFound) {
		return false, portal.ErrNoBirthDate
	}
	return ok, err
}

// Inputs is what Build needs. Store, Clients, Births, Writer and Settings
// are required; CareTeam is the clinical layer's, nil without it.
type Inputs struct {
	Store    portal.Store
	Clients  custapi.Reader
	Births   BirthVerifier
	CareTeam CareTeam
	Writer   *audit.Writer
	Settings *settings.Settings
	Clock    func() time.Time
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
		Store: in.Store, BirthDates: BirthDates{Clients: in.Births},
		Gate: portal.RoleGate{Clients: Clients{Reader: in.Clients, CareTeam: in.CareTeam}}, Writer: in.Writer,
		Clock: in.Clock, Settings: in.Settings, Booker: in.Booker, Purposes: purposes,
	})
	if err != nil {
		return Built{}, err
	}
	if in.Clients == nil || in.Births == nil {
		return Built{}, errors.New("portalwire: the client reader and birth-date check are required")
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
