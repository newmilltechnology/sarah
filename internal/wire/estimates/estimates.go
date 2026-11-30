// Package estimates is the estimates module's wiring: Good Faith
// Estimates and superbills, built from the estimates packages over the
// client record and scheduling.
package estimates

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/claims/claimsvc"
	"newmill-platform/internal/modules/customers/custsvc"
	estimatesm "newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/due"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/esthttp"
	"newmill-platform/internal/modules/estimates/feepg"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/modules/estimates/gfepg"
	"newmill-platform/internal/modules/estimates/gfesvc"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	"newmill-platform/internal/modules/estimates/sbpg"
	"newmill-platform/internal/modules/estimates/sbsvc"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/wire/wireutil"
)

// Module is Good Faith Estimates and superbills.
func Module() module.Module {
	return module.Module{Name: "estimates", Requires: []string{"customers", "scheduling"}, Migrations: estmigrations.FS,
		Settings: estimatesm.Settings, Data: func(c *module.Context) error {
			clients, ok1 := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			sched, ok2 := module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
			if !ok1 || !ok2 {
				return errors.New("estimates needs the client record and scheduling")
			}
			est, err := Estimates(c.Pool, clients, sched, c.Settings, pgusers.New(c.Pool), time.Local)
			if err != nil {
				return err
			}
			// Optional: with the Claims module in the build, a client it
			// will file claims for is not self-pay unless staff say so.
			if cov, ok := module.Get[claimsvc.Filing](c, wireutil.ServiceClaimsCoverage); ok {
				est.Coverage = cov
			}
			wireutil.AddRoutes(c, est.Routes())
			return nil
		}}
}

// Estimates builds the Good Faith Estimate and superbill routes over pool.
// It reads clients through custsvc (with the caller's own permission
// check), staff names through users.Lister and bookings through schedsvc;
// it reads no other module's tables. Dates are the clinic's: the server
// runs at the clinic, so its local zone is the clinic's (loc).
func Estimates(pool *pgxpool.Pool, clients *custsvc.Service, sched *schedsvc.Service, set *settings.Settings,
	staff users.Lister, loc *time.Location) (*esthttp.Deps, error) {
	if pool == nil || clients == nil || set == nil || staff == nil {
		return nil, errors.New("estimates: missing a dependency")
	}
	if loc == nil {
		loc = time.UTC
	}
	writer := audit.NewWriter(pgstore.New(pool))
	team := policyCareTeam{src: pgpolicy.New(pool)}
	feeStore := feepg.New(pool, false)
	fees, err := feesvc.NewService(feeStore, writer, team, "server")
	if err != nil {
		return nil, errors.New("estimates: fee service")
	}
	dir := staffDirectory{list: staff}
	gfes, err := gfesvc.NewService(gfesvc.Config{Store: gfepg.New(pool, false), Fees: feeStore,
		Clients: estClients{svc: clients}, Directory: dir, CareTeam: team, Settings: set, Writer: writer,
		Source: "server", Loc: loc})
	if err != nil {
		return nil, errors.New("estimates: estimate service")
	}
	sbs, err := sbsvc.NewService(sbsvc.Config{Store: sbpg.New(pool, false), Fees: feeStore,
		Clients: estClients{svc: clients}, Directory: dir, CareTeam: team, Settings: set, Writer: writer,
		Source: "server", Loc: loc})
	if err != nil {
		return nil, errors.New("estimates: superbill service")
	}
	d := &esthttp.Deps{Fees: fees, GFEs: gfes, Superbills: sbs, Settings: set, Loc: loc}
	if sched != nil {
		d.Bookings = estBookings{svc: sched, loc: loc}
	}
	return d, nil
}

// policyCareTeam answers the estimates services' care-team question from
// the clinic's policy. A lookup that fails answers no.
type policyCareTeam struct{ src *pgpolicy.Source }

func (p policyCareTeam) OnCareTeam(tenantID, clinician, client string) bool {
	pol, err := p.src.PolicyFor(context.Background(), tenantID, clinician)
	return err == nil && pol.CareTeam != nil && pol.CareTeam.OnCareTeam(tenantID, clinician, client)
}

// staffDirectory gives a clinician's display name for a printed document.
type staffDirectory struct{ list users.Lister }

func (s staffDirectory) DisplayName(ctx context.Context, tenantID, userID string) (string, bool, error) {
	all, err := s.list.ListByTenant(ctx, tenantID)
	if err != nil {
		return "", false, err
	}
	for _, u := range all {
		if u.ID == userID {
			return u.DisplayName, true, nil
		}
	}
	return "", false, nil
}

// estClients reads the client details a document must carry, through the
// client record's own permission check with the caller's actor.
type estClients struct{ svc *custsvc.Service }

func (c estClients) NameAndDOB(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, error) {
	cl, err := c.svc.GetDetails(ctx, a.TenantID, a, ref)
	if err != nil {
		return "", estapi.Date{}, err
	}
	y, m, d := cl.DateOfBirth.Date()
	return cl.LegalName, estapi.Date{Year: y, Month: m, Day: d}, nil
}

func (c estClients) NameDOBAddress(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, string, error) {
	cl, err := c.svc.GetDetails(ctx, a.TenantID, a, ref)
	if err != nil {
		return "", estapi.Date{}, "", err
	}
	y, m, d := cl.DateOfBirth.Date()
	return cl.LegalName, estapi.Date{Year: y, Month: m, Day: d}, clientAddress(cl.Address.Line1, cl.Address.Line2,
		cl.Address.City, cl.Address.Region, cl.Address.PostalCode), nil
}

// clientAddress joins the address parts into one line, skipping blanks.
func clientAddress(line1, line2, city, region, postal string) string {
	var parts []string
	for _, p := range []string{line1, line2, city, strings.TrimSpace(region + " " + postal)} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// estBookings lists the booked and confirmed appointments the caller may
// see, through schedsvc's own permission check, as dates in loc.
type estBookings struct {
	svc *schedsvc.Service
	loc *time.Location
}

func (b estBookings) Bookings(ctx context.Context, a authz.Actor, from, to time.Time) ([]due.Booking, error) {
	appts, _, err := b.svc.List(ctx, a, schedsvc.ListAll, from, to)
	if err != nil {
		return nil, err
	}
	return bookingsOf(appts, b.loc), nil
}

func bookingsOf(appts []scheduling.Appointment, loc *time.Location) []due.Booking {
	var out []due.Booking
	for _, ap := range appts {
		if ap.Status != scheduling.Booked && ap.Status != scheduling.Confirmed {
			continue
		}
		out = append(out, due.Booking{AppointmentID: ap.ID, ClientRef: ap.CustomerRef, TypeID: ap.TypeID,
			BookedOn: estapi.DateOf(ap.CreatedAt, loc), ServiceOn: estapi.DateOf(ap.Start, loc)})
	}
	return out
}
