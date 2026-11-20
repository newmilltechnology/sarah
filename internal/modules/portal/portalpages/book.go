package portalpages

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
)

// BookPrefix is where the public booking pages live: /portal/book/{clinic}.
const BookPrefix = "/portal/book/"

// Booking page limits.
const (
	// BookRatePerMinutePerIP is the booking section's per-IP limit.
	BookRatePerMinutePerIP = 20
	// bookPostsPerClinic bounds the requests one clinic takes a minute.
	bookPostsPerClinic = 30
	bookBodyBytes      = 16 << 10
	// BookingWindow is how far ahead the page offers openings.
	BookingWindow = 14 * 24 * time.Hour
	// bookingLead is how soon the first opening may start.
	bookingLead = 24 * time.Hour
)

// Book serves the public booking pages. A page exists only for a clinic
// with the portal and self-booking on; every other path is 404.
type Book struct {
	svc         *portal.Service
	openings    portal.Openings
	clock       func() time.Time
	clinicLimit *portalweb.Limiter
}

// NewBook returns the booking pages over svc and openings. clock nil is
// time.Now.
func NewBook(svc *portal.Service, openings portal.Openings, clock func() time.Time) *Book {
	if clock == nil {
		clock = time.Now
	}
	return &Book{svc: svc, openings: openings, clock: clock, clinicLimit: portalweb.NewLimiter(bookPostsPerClinic, clock)}
}

// BookSection returns the booking pages as a section to mount.
func BookSection(svc *portal.Service, openings portal.Openings, clock func() time.Time) portalweb.Section {
	return portalweb.Section{Prefix: BookPrefix, Handler: NewBook(svc, openings, clock),
		Policy: portalweb.Policy{RatePerMinutePerIP: BookRatePerMinutePerIP}}
}

// ServeHTTP implements http.Handler.
func (h *Book) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tenantID := strings.TrimPrefix(r.URL.Path, BookPrefix)
	if !ids.IsUUID(tenantID) || h.openings == nil || !h.svc.SelfBookingEnabled(r.Context(), tenantID) {
		portalweb.NotFound(w)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.page(w, r, tenantID, http.StatusOK, ensureCSRF(w, r), bookForm{})
	case http.MethodPost:
		h.post(w, r, tenantID)
	default:
		portalweb.NotFound(w)
	}
}

// openingView is one choice on the page.
type openingView struct {
	Value   string
	Label   string
	Checked bool
}

// bookForm is what the client typed, kept when the page comes back.
type bookForm struct {
	Choice  string
	Name    string
	Contact string
	Problem string
}

type bookView struct {
	CSRF     string
	Openings []openingView
	bookForm
}

// openingValue names an opening in the form: clinician, type and start.
func openingValue(o portal.Opening) string {
	return o.ClinicianID + "." + o.TypeID + "." + strconv.FormatInt(o.Start.Unix(), 10)
}

func openingLabel(o portal.Opening) string {
	loc := o.Location
	if loc == nil {
		loc = time.UTC
	}
	return o.Start.In(loc).Format("Mon 2 Jan, 3:04 PM") + " (" + loc.String() + ") · " + o.TypeName + " with " + o.ClinicianName
}

func (h *Book) window() (time.Time, time.Time) {
	from := h.clock().Add(bookingLead)
	return from, from.Add(BookingWindow)
}

func (h *Book) page(w http.ResponseWriter, r *http.Request, tenantID string, status int, csrf string, f bookForm) {
	from, to := h.window()
	list, err := h.openings.Openings(r.Context(), tenantID, from, to)
	if err != nil {
		internal(w)
		return
	}
	v := bookView{CSRF: csrf, bookForm: f}
	for _, o := range list {
		val := openingValue(o)
		v.Openings = append(v.Openings, openingView{Value: val, Label: openingLabel(o), Checked: val == f.Choice})
	}
	render(w, status, "Ask for an appointment", "book", v)
}

func (h *Book) post(w http.ResponseWriter, r *http.Request, tenantID string) {
	ctx := r.Context()
	if !h.clinicLimit.Allow(tenantID) {
		portalweb.TooMany(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, bookBodyBytes)
	if err := r.ParseForm(); err != nil {
		badRequest(w)
		return
	}
	csrf, ok := checkCSRF(r)
	if !ok {
		forbidden(w)
		return
	}
	f := bookForm{Choice: r.PostForm.Get("opening"), Name: strings.TrimSpace(r.PostForm.Get("name")),
		Contact: strings.TrimSpace(r.PostForm.Get("contact"))}
	clinician, typeID, start, ok := parseOpening(f.Choice)
	if !ok {
		f.Problem = "Pick one of the open times."
		h.page(w, r, tenantID, http.StatusUnprocessableEntity, csrf, f)
		return
	}
	// The slot must still be open, and inside the window the page offers.
	from, to := h.window()
	var chosen *portal.Opening
	if !start.Before(from) && start.Before(to) {
		list, err := h.openings.Openings(ctx, tenantID, start, start.Add(time.Second))
		if err != nil {
			internal(w)
			return
		}
		for i := range list {
			if list[i].ClinicianID == clinician && list[i].TypeID == typeID && list[i].Start.Equal(start) {
				chosen = &list[i]
				break
			}
		}
	}
	if chosen == nil {
		f.Choice, f.Problem = "", "That time is no longer open. Pick another."
		h.page(w, r, tenantID, http.StatusConflict, csrf, f)
		return
	}
	_, err := h.svc.RequestBooking(ctx, tenantID, portal.BookingRequest{
		ClinicianID: chosen.ClinicianID, AppointmentTypeID: chosen.TypeID, Start: chosen.Start, End: chosen.End,
		RequesterName: f.Name, RequesterContact: f.Contact,
	})
	switch {
	case err == nil:
		render(w, http.StatusOK, "Request sent", "booked", nil)
	case err == portal.ErrBadRequest:
		f.Problem = "Enter your name and a phone number or email the clinic can reach you at."
		h.page(w, r, tenantID, http.StatusUnprocessableEntity, csrf, f)
	case err == portal.ErrMissing:
		portalweb.NotFound(w)
	default:
		internal(w)
	}
}

// parseOpening reads an opening value.
func parseOpening(v string) (clinician, typeID string, start time.Time, ok bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 || !ids.IsUUID(parts[0]) || !ids.IsUUID(parts[1]) {
		return "", "", time.Time{}, false
	}
	sec, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || sec <= 0 {
		return "", "", time.Time{}, false
	}
	return parts[0], parts[1], time.Unix(sec, 0).UTC(), true
}
