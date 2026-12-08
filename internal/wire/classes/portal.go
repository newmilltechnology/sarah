package classes

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/module"
	cls "newmill-platform/internal/modules/classes"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/portal/portalweb"
	portalw "newmill-platform/internal/wire/portal"
	"newmill-platform/internal/wire/wireutil"
)

// PortalPrefix is where class booking sits in the customer portal.
const PortalPrefix = "/portal/account/classes/"

// portalDays is how far ahead the booking page looks.
const portalDays = 28

// portalJob reads attendees' first names for the booking page.
var portalJob = authz.SystemJob{Name: "classes.portal"}

// booker is what the page asks of the classes service.
type booker interface {
	OpeningsFor(ctx context.Context, cu cls.Customer, attendeeID, from, to string) ([]cls.Opening, error)
	BookFor(ctx context.Context, cu cls.Customer, sessionID, attendeeID string) (cls.Seat, error)
	CancelFor(ctx context.Context, cu cls.Customer, seatID string) (cls.Cancelled, error)
	SeatsFor(ctx context.Context, cu cls.Customer, attendees []string, from, to string) ([]cls.Seat, error)
}

// dependentsSource is the shape of the guardian check's list of who a
// guardian acts for (swim publishes it under wireutil.ServiceActsFor).
type dependentsSource interface {
	Dependents(ctx context.Context, tenantID, guardianID string) ([]string, error)
}

// portalPages is the booking page's parts.
type portalPages struct {
	svc        booker
	dependents func(ctx context.Context, tenantID, guardianID string) []string
	name       func(ctx context.Context, tenantID, customerID string) string
	today      func() time.Time
}

// providePortal hands the portal class booking for the customer portal:
// a customer books classes for themself and for anyone they act for (a
// guardian for their swimmers), seeing only the classes that person may
// take.
func providePortal(c *module.Context, svc *cls.Service, cust *custsvc.Service) error {
	p := &portalPages{svc: svc, today: func() time.Time { return time.Now().In(time.Local) }}
	p.dependents = func(ctx context.Context, tenantID, guardianID string) []string {
		src, ok := module.Get[dependentsSource](c, wireutil.ServiceActsFor)
		if !ok {
			return nil
		}
		list, err := src.Dependents(ctx, tenantID, guardianID)
		if err != nil {
			return nil
		}
		return list
	}
	p.name = func(ctx context.Context, tenantID, id string) string {
		d, err := cust.GetDetailsForJob(ctx, portalJob, tenantID, id)
		if err != nil {
			return "Attendee"
		}
		if d.GivenName != "" {
			return d.GivenName
		}
		return d.LegalName
	}
	return portalw.Provide(c, portalw.ServicePagesClasses, func(_ context.Context, _ *module.Context, in portalw.PagesIn) (portalw.PagesOut, error) {
		if in.Customer == nil {
			return portalw.PagesOut{}, nil
		}
		if err := p.mount(in.Customer); err != nil {
			return portalw.PagesOut{}, errors.New("classes pages")
		}
		return portalw.PagesOut{}, nil
	})
}

// mount adds the booking page and its two actions to the customer portal.
func (p *portalPages) mount(portal *customerweb.Portal) error {
	if portal == nil || p.svc == nil {
		return errors.New("classes: customer portal and service are required")
	}
	for pattern, h := range map[string]customerweb.Handler{
		"GET " + PortalPrefix + "book":    p.page,
		"POST " + PortalPrefix + "book":   p.book,
		"POST " + PortalPrefix + "cancel": p.cancel,
	} {
		if err := portal.Handle(pattern, h); err != nil {
			return err
		}
	}
	return nil
}

type person struct {
	ID, Name string
	Chosen   bool
}

type bookView struct {
	People   []person
	Attendee person
	Openings []cls.Opening
	Seats    []seatView
	Notice   string
	Error    string
}

type seatView struct {
	cls.Seat
	Name, Title string
	When        time.Time
}

// people is the customer and everyone they act for, the customer first.
func (p *portalPages) people(ctx context.Context, who customerweb.Customer) []person {
	out := []person{{ID: who.CustomerID, Name: "Me"}}
	for _, id := range p.dependents(ctx, who.TenantID, who.CustomerID) {
		if id != who.CustomerID {
			out = append(out, person{ID: id, Name: p.name(ctx, who.TenantID, id)})
		}
	}
	return out
}

var notices = map[string]string{"booked": "Booked.", "waiting": "The class is full: you are on the waiting list.", "cancelled": "Cancelled."}

var problems = map[string]string{
	"eligible": "That class is not open to them: it is for another level.",
	"full":     "That class has just been booked up, or has started.",
	"failed":   "That could not be done. Please try again.",
}

func (p *portalPages) page(w http.ResponseWriter, r *http.Request, who customerweb.Customer) {
	ctx := r.Context()
	cu := cls.Customer{TenantID: who.TenantID, CustomerID: who.CustomerID}
	v := bookView{People: p.people(ctx, who), Notice: notices[r.URL.Query().Get("notice")], Error: problems[r.URL.Query().Get("error")]}
	chosen := r.URL.Query().Get("for")
	for i := range v.People {
		if v.People[i].ID == chosen || (chosen == "" && i == len(v.People)-1) {
			v.People[i].Chosen, v.Attendee = true, v.People[i]
		}
	}
	if v.Attendee.ID == "" {
		portalweb.NotFound(w)
		return
	}
	from := p.today().Format("2006-01-02")
	to := p.today().AddDate(0, 0, portalDays).Format("2006-01-02")
	open, err := p.svc.OpeningsFor(ctx, cu, v.Attendee.ID, from, to)
	if err != nil {
		portalweb.NotFound(w)
		return
	}
	v.Openings = open
	ids := make([]string, 0, len(v.People))
	names := map[string]string{}
	for _, pe := range v.People {
		ids = append(ids, pe.ID)
		names[pe.ID] = pe.Name
	}
	titles := map[string]string{}
	when := map[string]time.Time{}
	for _, o := range open {
		titles[o.Session.ID], when[o.Session.ID] = o.Title, o.Session.StartsAt
	}
	if seats, err := p.svc.SeatsFor(ctx, cu, ids, from, to); err == nil {
		for _, st := range seats {
			if !st.Holds() {
				continue
			}
			v.Seats = append(v.Seats, seatView{Seat: st, Name: names[st.AttendeeRef], Title: titles[st.SessionID], When: when[st.SessionID]})
		}
	}
	var b bytes.Buffer
	if err := bookPage.Execute(&b, v); err != nil {
		portalweb.NotFound(w)
		return
	}
	_ = portalweb.RenderShell(w, portalweb.ShellPage{Title: "Book a class", Main: template.HTML(b.String())})
}

// back is the booking page for attendee, with a notice or error code.
func back(w http.ResponseWriter, r *http.Request, attendee, key, code string) {
	q := url.Values{}
	if ids.IsUUID(attendee) {
		q.Set("for", attendee)
	}
	q.Set(key, code)
	http.Redirect(w, r, PortalPrefix+"book?"+q.Encode(), http.StatusSeeOther)
}

func (p *portalPages) book(w http.ResponseWriter, r *http.Request, who customerweb.Customer) {
	if err := r.ParseForm(); err != nil {
		portalweb.NotFound(w)
		return
	}
	attendee, session := r.PostForm.Get("attendee"), r.PostForm.Get("session")
	cu := cls.Customer{TenantID: who.TenantID, CustomerID: who.CustomerID}
	st, err := p.svc.BookFor(r.Context(), cu, session, attendee)
	switch {
	case errors.Is(err, cls.ErrNotEligible):
		back(w, r, attendee, "error", "eligible")
	case errors.Is(err, cls.ErrConflict):
		back(w, r, attendee, "error", "full")
	case err != nil:
		back(w, r, attendee, "error", "failed")
	case st.Status == cls.SeatWaiting:
		back(w, r, attendee, "notice", "waiting")
	default:
		back(w, r, attendee, "notice", "booked")
	}
}

func (p *portalPages) cancel(w http.ResponseWriter, r *http.Request, who customerweb.Customer) {
	if err := r.ParseForm(); err != nil {
		portalweb.NotFound(w)
		return
	}
	attendee := r.PostForm.Get("attendee")
	cu := cls.Customer{TenantID: who.TenantID, CustomerID: who.CustomerID}
	if _, err := p.svc.CancelFor(r.Context(), cu, r.PostForm.Get("seat")); err != nil {
		back(w, r, attendee, "error", "failed")
		return
	}
	back(w, r, attendee, "notice", "cancelled")
}

var bookPage = template.Must(template.New("book").Parse(`<h1>Book a class</h1>
{{if .Notice}}<p class="notice">{{.Notice}}</p>{{end}}{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
{{if gt (len .People) 1}}<form method="get" action="` + PortalPrefix + `book"><label>Booking for
  <select name="for">{{range .People}}<option value="{{.ID}}"{{if .Chosen}} selected{{end}}>{{.Name}}</option>{{end}}</select></label>
  <button type="submit">Show classes</button></form>{{end}}
<h2>Classes {{.Attendee.Name}} can book</h2>
{{if .Openings}}<table><thead><tr><th>Class</th><th>When</th><th>Where</th><th>Places</th><th></th></tr></thead><tbody>
{{range .Openings}}<tr><td>{{.Title}}</td><td>{{.Session.StartsAt.Format "Mon 2 Jan, 15:04"}}</td><td>{{.Location}}</td>
  <td>{{if .Free}}{{.Free}} left{{else}}waiting list{{end}}</td>
  <td><form method="post" action="` + PortalPrefix + `book"><input type="hidden" name="attendee" value="{{$.Attendee.ID}}"><input type="hidden" name="session" value="{{.Session.ID}}"><button type="submit">{{if .Free}}Book{{else}}Join waiting list{{end}}</button></form></td></tr>
{{end}}</tbody></table>{{else}}<p>No classes are open to {{.Attendee.Name}} in the next four weeks.</p>{{end}}
<h2>Booked</h2>
{{if .Seats}}<ul>{{range .Seats}}<li>{{.Name}}: {{if .Title}}{{.Title}}, {{.When.Format "Mon 2 Jan, 15:04"}}{{else}}a class{{end}} ({{.Status}})
  <form method="post" action="` + PortalPrefix + `cancel" style="display:inline"><input type="hidden" name="attendee" value="{{.AttendeeRef}}"><input type="hidden" name="seat" value="{{.ID}}"><button type="submit">Cancel</button></form></li>{{end}}</ul>{{else}}<p>Nothing booked yet.</p>{{end}}
<p><a href="/portal/account/">Back to my account</a></p>`))
