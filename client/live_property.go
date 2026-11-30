//go:build !assembly || m_property

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// The Property pages: properties and their units, maintenance requests
// (approve and assign, decline, schedule, finish) and approved vendors. They
// ask the server's property routes; the server decides who may do what and
// audits it, and the pages only hide what a role cannot use.

// propertyAPI is what the Property pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type propertyAPI interface {
	Properties(ctx context.Context) ([]coreclient.Property, error)
	CreateProperty(ctx context.Context, p coreclient.Property) (coreclient.Property, error)
	PropertyDetail(ctx context.Context, id string) (coreclient.PropertyDetail, error)
	CreateUnit(ctx context.Context, propertyID string, u coreclient.PropertyUnit) (coreclient.PropertyUnit, error)
	MaintenanceRequests(ctx context.Context, openOnly bool) ([]coreclient.MaintenanceRequest, error)
	OpenMaintenanceRequest(ctx context.Context, in coreclient.NewMaintenanceRequest) (coreclient.MaintenanceRequest, error)
	ApproveMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (coreclient.MaintenanceRequest, error)
	AssignMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (coreclient.MaintenanceRequest, error)
	DeclineMaintenanceRequest(ctx context.Context, id, reason string) (coreclient.MaintenanceRequest, error)
	MoveMaintenanceRequest(ctx context.Context, id, to, scheduledFor string) (coreclient.MaintenanceRequest, error)
	Vendors(ctx context.Context) ([]coreclient.Vendor, error)
	CreateVendor(ctx context.Context, v coreclient.Vendor) (coreclient.Vendor, error)
	UpdateVendor(ctx context.Context, v coreclient.Vendor) (coreclient.Vendor, error)
	VendorMembers(ctx context.Context, vendorID string) ([]string, error)
	AddVendorMember(ctx context.Context, vendorID, userID string) error
	RemoveVendorMember(ctx context.Context, userID string) error
	Arrears(ctx context.Context) ([]coreclient.Arrears, error)
	WriteOffLease(ctx context.Context, leaseID, on string) error
	propertyPeopleAPI
	propertyDepositAPI
	propertyDocsAPI
}

var _ propertyAPI = (*coreclient.Client)(nil)

// Messages the pages show, chosen by a code in the address, never by text
// from it.
var propertyMessages = map[string]string{
	"opened":    "Request opened. It waits for approval.",
	"emergency": "Emergency opened. It skips approval: assign someone now.",
	"approved":  "Approved and assigned.",
	"declined":  "Declined. The reason is kept with the request.",
	"assigned":  "Assigned.",
	"moved":     "Saved.",
	"vendor":    "Vendor saved.",
	"archived":  "Vendor archived. It keeps its old requests and takes no new ones.",
	"linked":    "Vendor user linked. They now see this vendor's jobs.",
	"unlinked":  "Vendor user unlinked. They no longer see any jobs.",
	"writeoff":  "Written off. The lease leaves Arrears; its residents' data is erased after the keep-for days in Settings.",
	"invalid":   "That was not accepted. Check the fields and try again.",
	"forbidden": "Only the administrator can do that, or the property module is off in Settings.",
	"failed":    "The server could not do that.",
}

const propertyMissing = "Property management is not available in this build."

// The trades and request categories, in the order the pages list them.
var propertyCategories = []string{"plumbing", "electrical", "heating_cooling", "appliance", "structural", "pest", "other"}

func (h *liveHandler) propertyAPI() (propertyAPI, bool) {
	p, ok := h.api.(propertyAPI)
	return p, ok
}

// propertyRoutes serves everything under /property.
func (h *liveHandler) propertyRoutes(w http.ResponseWriter, r *http.Request) {
	p, ok := h.propertyAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Property", Me: me, Nav: "property", Error: propertyMissing})
		return
	}
	if h.propertyPeopleRoutes(w, r, p) {
		return
	}
	path, post := r.URL.Path, r.Method == http.MethodPost
	q := r.URL.Query()
	notice, errMsg := propertyMessages[q.Get("notice")], propertyMessages[q.Get("error")]
	switch {
	case path == "/property" && !post:
		h.propertyHome(w, r, p, notice, errMsg)
	case path == "/property/properties" && post:
		h.propertyCreate(w, r, p)
	case strings.HasPrefix(path, "/property/p/"):
		rest := strings.TrimPrefix(path, "/property/p/")
		if id, ok := strings.CutSuffix(rest, "/units"); ok && post {
			h.propertyUnitCreate(w, r, p, id)
			return
		}
		if post || strings.Contains(rest, "/") {
			writePlain(w, http.StatusNotFound, "not found\n")
			return
		}
		h.propertyDetail(w, r, p, rest, notice, errMsg)
	case path == "/property/arrears" && !post:
		h.propertyArrears(w, r, p, notice, errMsg)
	case strings.HasPrefix(path, "/property/arrears/") && strings.HasSuffix(path, "/write-off") && post:
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/property/arrears/"), "/write-off")
		err := p.WriteOffLease(r.Context(), id, h.clock().Format("2006-01-02"))
		h.propertyBack(w, r, "/property/arrears", err, "writeoff")
	case path == "/property/requests" && !post:
		h.propertyRequests(w, r, p, q.Get("all") == "1", notice, errMsg)
	case path == "/property/requests" && post:
		h.propertyRequestOpen(w, r, p)
	case strings.HasPrefix(path, "/property/requests/") && post:
		h.propertyRequestAct(w, r, p, strings.TrimPrefix(path, "/property/requests/"))
	case path == "/property/vendors" && !post:
		h.propertyVendors(w, r, p, notice, errMsg)
	case path == "/property/vendors" && post:
		h.propertyVendorCreate(w, r, p)
	case strings.HasPrefix(path, "/property/vendors/") && strings.HasSuffix(path, "/archive") && post:
		h.propertyVendorArchive(w, r, p, strings.TrimSuffix(strings.TrimPrefix(path, "/property/vendors/"), "/archive"))
	case strings.HasPrefix(path, "/property/vendors/") && strings.HasSuffix(path, "/members") && post:
		h.propertyMemberAdd(w, r, p, strings.TrimSuffix(strings.TrimPrefix(path, "/property/vendors/"), "/members"))
	case strings.HasPrefix(path, "/property/members/") && strings.HasSuffix(path, "/remove") && post:
		err := p.RemoveVendorMember(r.Context(), strings.TrimSuffix(strings.TrimPrefix(path, "/property/members/"), "/remove"))
		h.propertyBack(w, r, "/property/vendors", err, "unlinked")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// propertyErrCode is the message code for a failed change.
func propertyErrCode(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict:
			return "invalid"
		case http.StatusForbidden:
			return "forbidden"
		}
	}
	return "failed"
}

// propertyBack redirects after a change: to back with a notice, or with an
// error code; a signed-out session goes to sign-in.
func (h *liveHandler) propertyBack(w http.ResponseWriter, r *http.Request, back string, err error, notice string) {
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	switch {
	case err == nil:
		redirect(w, back+sep+"notice="+notice)
	case h.signedOutOn(err):
		h.fail(w, r, err)
	default:
		redirect(w, back+sep+"error="+propertyErrCode(err))
	}
}

// rentCents reads an optional dollar amount as cents, with the
// estimates page's parser; empty is zero.
func rentCents(s string) (int64, bool) {
	if strings.TrimSpace(s) == "" {
		return 0, true
	}
	return parseCents(s)
}

// dollars formats cents for a page, such as "$1,500.00".
func dollars(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	out := "$" + whole + "." + strconv.FormatInt(cents%100/10, 10) + strconv.FormatInt(cents%10, 10)
	if neg {
		return "-" + out
	}
	return out
}

func wordsOf(s string) string { return strings.ReplaceAll(s, "_", " ") }

// --- properties and units.

type propertyHomeView struct {
	Admin      bool
	Properties []coreclient.Property
	Pending    int
	Emergency  int
}

func (h *liveHandler) propertyHome(w http.ResponseWriter, r *http.Request, p propertyAPI, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := propertyHomeView{Admin: me.Role == "admin"}
	page := pageView{Title: "Property", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	props, err := p.Properties(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = friendly(err)
		h.render(w, r, "property", page)
		return
	}
	v.Properties = props
	if reqs, err := p.MaintenanceRequests(ctx, true); err == nil {
		for _, q := range reqs {
			if q.Status == "pending" {
				v.Pending++
			}
			if q.Emergency && q.AssigneeUserID == "" && q.AssigneeVendorID == "" {
				v.Emergency++
			}
		}
	}
	h.render(w, r, "property", page)
}

func (h *liveHandler) propertyCreate(w http.ResponseWriter, r *http.Request, p propertyAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	made, err := p.CreateProperty(r.Context(), coreclient.Property{Name: f("name"), Street: f("street"), City: f("city"),
		Region: f("region"), PostalCode: f("postal_code"), Kind: f("kind")})
	if err != nil {
		h.propertyBack(w, r, "/property", err, "")
		return
	}
	redirect(w, "/property/p/"+url.PathEscape(made.ID))
}

type unitRow struct {
	coreclient.PropertyUnit
	Rent string
}

type propertyDetailView struct {
	Admin    bool
	Property coreclient.Property
	Units    []unitRow
}

func (h *liveHandler) propertyDetail(w http.ResponseWriter, r *http.Request, p propertyAPI, id, notice, errMsg string) {
	_, me := h.state()
	d, err := p.PropertyDetail(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := propertyDetailView{Admin: me.Role == "admin", Property: d.Property}
	for _, u := range d.Units {
		v.Units = append(v.Units, unitRow{PropertyUnit: u, Rent: dollars(u.MarketRentCents)})
	}
	h.render(w, r, "property_detail", pageView{Title: d.Property.Name, Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) propertyUnitCreate(w http.ResponseWriter, r *http.Request, p propertyAPI, propertyID string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	back := "/property/p/" + url.PathEscape(propertyID)
	n := func(k string) (int, bool) {
		s := strings.TrimSpace(r.FormValue(k))
		if s == "" {
			return 0, true
		}
		v, err := strconv.Atoi(s)
		return v, err == nil
	}
	beds, ok1 := n("bedrooms")
	baths, ok2 := n("bathrooms")
	halves, ok3 := n("half_baths")
	feet, ok4 := n("square_feet")
	rent, ok5 := rentCents(r.FormValue("market_rent"))
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		redirect(w, back+"?error=invalid")
		return
	}
	_, err := p.CreateUnit(r.Context(), propertyID, coreclient.PropertyUnit{Label: strings.TrimSpace(r.FormValue("label")),
		Bedrooms: beds, Bathrooms: baths, HalfBaths: halves, SquareFeet: feet, MarketRentCents: rent, Status: strings.TrimSpace(r.FormValue("status"))})
	h.propertyBack(w, r, back, err, "moved")
}

// --- maintenance requests.

// assigneeOption is one choice in an assign list: "user:<id>" or
// "vendor:<id>".
type assigneeOption struct {
	Value, Label string
}

type requestRow struct {
	coreclient.MaintenanceRequest
	Unit         string
	Assignee     string
	Created      time.Time
	CategoryText string
	StatusText   string
}

type propertyRequestsView struct {
	Admin     bool
	All       bool
	Units     []assigneeOption // unit id and "Property, unit" label
	Assignees []assigneeOption
	Pending   []requestRow
	Active    []requestRow
	Closed    []requestRow
	Today     string
}

// unitLabels returns every unit of every property, labelled
// "Property, unit", in name order.
func unitLabels(ctx context.Context, p propertyAPI) ([]assigneeOption, error) {
	props, err := p.Properties(ctx)
	if err != nil {
		return nil, err
	}
	var out []assigneeOption
	for _, pr := range props {
		if pr.Archived {
			continue
		}
		d, err := p.PropertyDetail(ctx, pr.ID)
		if err != nil {
			return nil, err
		}
		for _, u := range d.Units {
			out = append(out, assigneeOption{Value: u.ID, Label: pr.Name + ", " + u.Label})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

func (h *liveHandler) propertyRequests(w http.ResponseWriter, r *http.Request, p propertyAPI, all bool, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := propertyRequestsView{Admin: me.Role == "admin", All: all, Today: h.clock().In(h.loc).Format("2006-01-02")}
	page := pageView{Title: "Maintenance requests", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	reqs, err := p.MaintenanceRequests(ctx, !all)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = friendly(err)
		h.render(w, r, "property_requests", page)
		return
	}
	units, err := unitLabels(ctx, p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v.Units = units
	unitName := map[string]string{}
	for _, u := range units {
		unitName[u.Value] = u.Label
	}
	names := map[string]string{}
	if staff, err := h.api.Staff(ctx); err == nil {
		for _, s := range staff {
			names["user:"+s.ID] = s.DisplayName
			if s.Role == "admin" || s.Role == "maintenance_tech" {
				v.Assignees = append(v.Assignees, assigneeOption{Value: "user:" + s.ID, Label: s.DisplayName})
			}
		}
	}
	if vendors, err := p.Vendors(ctx); err == nil {
		for _, vd := range vendors {
			names["vendor:"+vd.ID] = vd.Name
			if !vd.Archived {
				v.Assignees = append(v.Assignees, assigneeOption{Value: "vendor:" + vd.ID, Label: vd.Name + " (vendor)"})
			}
		}
	}
	for _, q := range reqs {
		row := requestRow{MaintenanceRequest: q, Unit: unitName[q.UnitID], Created: q.CreatedAt,
			CategoryText: wordsOf(q.Category), StatusText: wordsOf(q.Status)}
		if row.Unit == "" {
			row.Unit = "Unit no longer listed"
		}
		switch {
		case q.AssigneeUserID != "":
			row.Assignee = names["user:"+q.AssigneeUserID]
		case q.AssigneeVendorID != "":
			row.Assignee = names["vendor:"+q.AssigneeVendorID]
		}
		switch q.Status {
		case "pending":
			v.Pending = append(v.Pending, row)
		case "declined", "done", "cancelled":
			v.Closed = append(v.Closed, row)
		default:
			v.Active = append(v.Active, row)
		}
	}
	// Emergencies first, then oldest first: the longest wait at the top.
	order := func(rows []requestRow) {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Emergency != rows[j].Emergency {
				return rows[i].Emergency
			}
			return rows[i].Created.Before(rows[j].Created)
		})
	}
	order(v.Pending)
	order(v.Active)
	h.render(w, r, "property_requests", page)
}

func (h *liveHandler) propertyRequestOpen(w http.ResponseWriter, r *http.Request, p propertyAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	emergency := r.FormValue("emergency") == "on"
	_, err := p.OpenMaintenanceRequest(r.Context(), coreclient.NewMaintenanceRequest{UnitID: f("unit_id"), Category: f("category"),
		Priority: f("priority"), Summary: f("summary"), Details: f("details"), Emergency: emergency})
	notice := "opened"
	if emergency {
		notice = "emergency"
	}
	h.propertyBack(w, r, "/property/requests", err, notice)
}

// splitAssignee reads "user:<id>" or "vendor:<id>".
func splitAssignee(s string) (userID, vendorID string, ok bool) {
	kind, id, found := strings.Cut(strings.TrimSpace(s), ":")
	switch {
	case !found || id == "":
		return "", "", false
	case kind == "user":
		return id, "", true
	case kind == "vendor":
		return "", id, true
	}
	return "", "", false
}

func (h *liveHandler) propertyRequestAct(w http.ResponseWriter, r *http.Request, p propertyAPI, rest string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	id, action, ok := strings.Cut(rest, "/")
	if !ok || id == "" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	back := "/property/requests"
	ctx := r.Context()
	var err error
	notice := "moved"
	switch action {
	case "approve", "assign":
		userID, vendorID, ok := splitAssignee(r.FormValue("assignee"))
		if !ok {
			redirect(w, back+"?error=invalid")
			return
		}
		if action == "approve" {
			_, err = p.ApproveMaintenanceRequest(ctx, id, userID, vendorID)
			notice = "approved"
		} else {
			_, err = p.AssignMaintenanceRequest(ctx, id, userID, vendorID)
			notice = "assigned"
		}
	case "decline":
		_, err = p.DeclineMaintenanceRequest(ctx, id, strings.TrimSpace(r.FormValue("reason")))
		notice = "declined"
	case "move":
		to := strings.TrimSpace(r.FormValue("to"))
		on := ""
		if to == "scheduled" {
			on = strings.TrimSpace(r.FormValue("on"))
			if _, perr := time.Parse("2006-01-02", on); perr != nil {
				redirect(w, back+"?error=invalid")
				return
			}
		}
		_, err = p.MoveMaintenanceRequest(ctx, id, to, on)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	h.propertyBack(w, r, back, err, notice)
}

// --- vendors.

type vendorRow struct {
	coreclient.Vendor
	TradeText string
	Members   []assigneeOption // linked vendor-role users: id, name
}

type propertyVendorsView struct {
	Admin   bool
	Vendors []vendorRow
	Trades  []assigneeOption
	// Unlinked are the vendor-role staff not yet linked to a vendor.
	Unlinked []assigneeOption
}

func (h *liveHandler) propertyVendors(w http.ResponseWriter, r *http.Request, p propertyAPI, notice, errMsg string) {
	_, me := h.state()
	v := propertyVendorsView{Admin: me.Role == "admin"}
	for _, c := range propertyCategories {
		v.Trades = append(v.Trades, assigneeOption{Value: c, Label: wordsOf(c)})
	}
	page := pageView{Title: "Vendors", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	list, err := p.Vendors(r.Context())
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = friendly(err)
	}
	names, vendorUsers := map[string]string{}, []coreclient.Staff{}
	if v.Admin {
		if staff, err := h.api.Staff(r.Context()); err == nil {
			for _, s := range staff {
				names[s.ID] = s.DisplayName
				if s.Role == "vendor" {
					vendorUsers = append(vendorUsers, s)
				}
			}
		}
	}
	linked := map[string]bool{}
	for _, vd := range list {
		row := vendorRow{Vendor: vd, TradeText: wordsOf(vd.Trade)}
		if v.Admin {
			ids, err := p.VendorMembers(r.Context(), vd.ID)
			if err != nil && page.Error == "" {
				page.Error = friendly(err)
			}
			for _, id := range ids {
				linked[id] = true
				name := names[id]
				if name == "" {
					name = "A disabled user"
				}
				row.Members = append(row.Members, assigneeOption{Value: id, Label: name})
			}
		}
		v.Vendors = append(v.Vendors, row)
	}
	for _, s := range vendorUsers {
		if !linked[s.ID] {
			v.Unlinked = append(v.Unlinked, assigneeOption{Value: s.ID, Label: s.DisplayName})
		}
	}
	h.render(w, r, "property_vendors", page)
}

func (h *liveHandler) propertyVendorCreate(w http.ResponseWriter, r *http.Request, p propertyAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	_, err := p.CreateVendor(r.Context(), coreclient.Vendor{Name: f("name"), Trade: f("trade"), Phone: f("phone"), Email: f("email")})
	h.propertyBack(w, r, "/property/vendors", err, "vendor")
}

func (h *liveHandler) propertyMemberAdd(w http.ResponseWriter, r *http.Request, p propertyAPI, vendorID string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	err := p.AddVendorMember(r.Context(), vendorID, strings.TrimSpace(r.FormValue("user_id")))
	h.propertyBack(w, r, "/property/vendors", err, "linked")
}

func (h *liveHandler) propertyVendorArchive(w http.ResponseWriter, r *http.Request, p propertyAPI, id string) {
	ctx := r.Context()
	list, err := p.Vendors(ctx)
	if err != nil {
		h.propertyBack(w, r, "/property/vendors", err, "")
		return
	}
	for _, v := range list {
		if v.ID == id {
			v.Archived = true
			_, err = p.UpdateVendor(ctx, v)
			h.propertyBack(w, r, "/property/vendors", err, "archived")
			return
		}
	}
	redirect(w, "/property/vendors?error=invalid")
}

func init() {
	propertyNav := `<div class="crumbs"><a href="/property">Properties</a> · <a href="/property/residents">Residents</a> · <a href="/property/leases">Leases</a> · <a href="/property/requests">Maintenance requests</a> · <a href="/property/vendors">Vendors</a> · <a href="/property/arrears">Arrears</a></div>`
	livePages["property"] = `{{define "content"}}{{$d := .Data}}` + propertyNav + `<h1>Properties</h1>
{{if $d.Emergency}}<p class="error">{{$d.Emergency}} emergency request{{if ne $d.Emergency 1}}s{{end}} with no one assigned. <a href="/property/requests">Assign now</a>.</p>{{end}}
{{if $d.Pending}}<p><a href="/property/requests">{{$d.Pending}} request{{if ne $d.Pending 1}}s{{end}} waiting for approval</a></p>{{end}}
<section class="panel">
  <h2>Properties</h2>
  {{if $d.Properties}}<table><thead><tr><th>Name</th><th>Address</th><th>Kind</th></tr></thead><tbody>
  {{range $d.Properties}}<tr><td><a href="/property/p/{{.ID}}">{{.Name}}</a>{{if .Archived}} <span class="pill archived">archived</span>{{end}}</td><td>{{.Street}}, {{.City}}{{if .Region}}, {{.Region}}{{end}}</td><td>{{.Kind}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No properties yet.</p>{{end}}
</section>
{{if $d.Admin}}<section class="panel">
  <h2>Add a property</h2>
  <form class="record" method="post" action="/property/properties">
    <label>Name <input name="name" required maxlength="120"></label>
    <label>Kind <select name="kind"><option value="residential">Residential</option><option value="commercial">Commercial</option></select></label>
    <label class="span2">Street <input name="street" required maxlength="200"></label>
    <label>City <input name="city" required maxlength="100"></label>
    <label>State <input name="region" maxlength="50"></label>
    <label>Postal code <input name="postal_code" maxlength="20"></label>
    <div class="span2"><button type="submit">Add property</button></div>
  </form>
</section>{{end}}{{end}}`
	livePages["property_detail"] = `{{define "content"}}{{$d := .Data}}` + propertyNav + `<h1>{{$d.Property.Name}}</h1>
<p class="hint">{{$d.Property.Street}}, {{$d.Property.City}}{{if $d.Property.Region}}, {{$d.Property.Region}}{{end}} {{$d.Property.PostalCode}} · {{$d.Property.Kind}}</p>
<section class="panel">
  <h2>Units</h2>
  {{if $d.Units}}<table><thead><tr><th>Unit</th><th>Rooms</th><th>Square feet</th><th>Market rent</th><th>Status</th></tr></thead><tbody>
  {{range $d.Units}}<tr><td>{{.Label}}</td><td>{{.Bedrooms}} bed, {{.Bathrooms}} bath{{if .HalfBaths}}, {{.HalfBaths}} half{{end}}</td><td>{{if .SquareFeet}}{{.SquareFeet}}{{end}}</td><td>{{.Rent}}</td><td><span class="pill {{if eq .Status "occupied"}}active{{else if eq .Status "vacant"}}confirmed{{else}}archived{{end}}">{{.Status}}</span></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No units yet.</p>{{end}}
</section>
{{if $d.Admin}}<section class="panel">
  <h2>Add a unit</h2>
  <form class="record" method="post" action="/property/p/{{$d.Property.ID}}/units">
    <label>Unit <input name="label" required maxlength="40" placeholder="2B"></label>
    <label>Status <select name="status"><option value="vacant">Vacant</option><option value="offline">Offline</option></select></label>
    <label>Bedrooms <input name="bedrooms" type="number" min="0" max="20"></label>
    <label>Bathrooms <input name="bathrooms" type="number" min="0" max="20"></label>
    <label>Half baths <input name="half_baths" type="number" min="0" max="10"></label>
    <label>Square feet <input name="square_feet" type="number" min="0" max="1000000"></label>
    <label>Market rent <input name="market_rent" inputmode="decimal" placeholder="1500.00"></label>
    <div class="span2"><button type="submit">Add unit</button></div>
  </form>
</section>{{end}}{{end}}`
	livePages["property_requests"] = `{{define "content"}}{{$d := .Data}}` + propertyNav + `<h1>Maintenance requests</h1>
<p>{{if $d.All}}<a href="/property/requests">Show unfinished only</a>{{else}}<a href="/property/requests?all=1">Show finished and declined too</a>{{end}}</p>
<section class="panel">
  <h2>Waiting for approval</h2>
  {{if $d.Pending}}<table><thead><tr><th>Unit</th><th>Request</th><th>Opened</th>{{if $d.Admin}}<th>Approve and assign</th><th>Decline</th>{{end}}</tr></thead><tbody>
  {{range $d.Pending}}<tr><td>{{.Unit}}</td><td>{{.Summary}}<br><span class="hint">{{.CategoryText}} · {{.Priority}}</span>{{if .Details}}<br><span class="hint">{{.Details}}</span>{{end}}</td><td>{{stamp .CreatedAt}}</td>
    {{if $d.Admin}}<td><form class="inline" method="post" action="/property/requests/{{.ID}}/approve"><select name="assignee" required><option value="">Assign to</option>{{range $d.Assignees}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select> <button type="submit">Approve</button></form></td>
    <td><form class="inline" method="post" action="/property/requests/{{.ID}}/decline"><input name="reason" required maxlength="500" placeholder="Reason the resident sees"> <button type="submit" class="quiet">Decline</button></form></td>{{end}}</tr>
  {{end}}</tbody></table>{{else}}<p class="empty">Nothing waiting.</p>{{end}}
</section>
<section class="panel">
  <h2>Approved and under way</h2>
  {{if $d.Active}}<table><thead><tr><th>Unit</th><th>Request</th><th>Assigned to</th><th>Status</th>{{if $d.Admin}}<th>Reassign</th>{{end}}<th>Next</th></tr></thead><tbody>
  {{range $d.Active}}<tr><td>{{.Unit}}</td><td>{{if .Emergency}}<span class="pill cancelled">emergency</span> {{end}}{{.Summary}}<br><span class="hint">{{.CategoryText}} · {{.Priority}}</span></td>
    <td>{{if .Assignee}}{{.Assignee}}{{else}}<span class="error">No one yet</span>{{end}}</td>
    <td><span class="pill confirmed">{{.StatusText}}</span>{{if .ScheduledFor}}<br><span class="hint">{{.ScheduledFor}}</span>{{end}}</td>
    {{if $d.Admin}}<td><form class="inline" method="post" action="/property/requests/{{.ID}}/assign"><select name="assignee" required><option value="">Assign to</option>{{range $d.Assignees}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select> <button type="submit" class="quiet">Assign</button></form></td>{{end}}
    <td><form class="inline" method="post" action="/property/requests/{{.ID}}/move"><input type="hidden" name="to" value="scheduled"><input name="on" type="date" min="{{$d.Today}}" required> <button type="submit" class="quiet">Schedule</button></form>
      {{if ne .Status "in_progress"}}<form class="inline" method="post" action="/property/requests/{{.ID}}/move"><input type="hidden" name="to" value="in_progress"><button type="submit" class="quiet">Start</button></form>{{end}}
      <form class="inline" method="post" action="/property/requests/{{.ID}}/move"><input type="hidden" name="to" value="done"><button type="submit">Done</button></form>
      {{if ne .Status "in_progress"}}<form class="inline" method="post" action="/property/requests/{{.ID}}/move"><input type="hidden" name="to" value="cancelled"><button type="submit" class="quiet">Cancel</button></form>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">Nothing under way.</p>{{end}}
</section>
{{if $d.All}}<section class="panel">
  <h2>Finished and declined</h2>
  {{if $d.Closed}}<table><thead><tr><th>Unit</th><th>Request</th><th>Status</th><th>Closed</th></tr></thead><tbody>
  {{range $d.Closed}}<tr><td>{{.Unit}}</td><td>{{.Summary}}{{if .DeclineReason}}<br><span class="hint">Declined: {{.DeclineReason}}</span>{{end}}</td><td><span class="pill archived">{{.Status}}</span></td><td>{{.ClosedAt}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">None.</p>{{end}}
</section>{{end}}
<section class="panel">
  <h2>Open a request</h2>
  {{if $d.Units}}<form class="record" method="post" action="/property/requests">
    <label>Unit <select name="unit_id" required><option value="">Pick a unit</option>{{range $d.Units}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select></label>
    <label>Category <select name="category">` + categoryOptions() + `</select></label>
    <label>Priority <select name="priority"><option value="normal">Normal</option><option value="low">Low</option><option value="urgent">Urgent</option></select></label>
    <label><input type="checkbox" name="emergency"> Emergency: skips approval</label>
    <label class="span2">What needs fixing <input name="summary" required maxlength="200"></label>
    <label class="span2">Details <textarea name="details" rows="3" maxlength="2000"></textarea></label>
    <div class="span2"><button type="submit">Open request</button></div>
  </form>{{else}}<p class="empty">Add a property and its units first.</p>{{end}}
</section>{{end}}`
	livePages["property_vendors"] = `{{define "content"}}{{$d := .Data}}` + propertyNav + `<h1>Approved vendors</h1>
<section class="panel">
  {{if $d.Vendors}}<table><thead><tr><th>Name</th><th>Trade</th><th>Phone</th><th>Email</th>{{if $d.Admin}}<th>People who sign in</th>{{end}}<th></th></tr></thead><tbody>
  {{range $d.Vendors}}<tr><td>{{.Name}}</td><td>{{.TradeText}}</td><td>{{.Phone}}</td><td>{{.Email}}</td>
    {{if $d.Admin}}<td>{{range .Members}}{{.Label}} <form class="inline" method="post" action="/property/members/{{.Value}}/remove"><button type="submit" class="quiet">Unlink</button></form><br>{{end}}
      {{if and (not .Archived) $d.Unlinked}}<form class="inline" method="post" action="/property/vendors/{{.ID}}/members"><select name="user_id" required><option value="">Link a vendor user</option>{{range $d.Unlinked}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select> <button type="submit">Link</button></form>{{end}}</td>{{end}}
    <td>{{if .Archived}}<span class="pill archived">archived</span>{{else if $d.Admin}}<form class="inline" method="post" action="/property/vendors/{{.ID}}/archive"><button type="submit" class="quiet">Archive</button></form>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No vendors yet.</p>{{end}}
</section>
{{if $d.Admin}}<section class="panel">
  <h2>Add a vendor</h2>
  <form class="record" method="post" action="/property/vendors">
    <label>Name <input name="name" required maxlength="120"></label>
    <label>Trade <select name="trade">{{range $d.Trades}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select></label>
    <label>Phone <input name="phone" placeholder="+15555550100"></label>
    <label>Email <input name="email" type="email" maxlength="254"></label>
    <div class="span2"><button type="submit">Add vendor</button></div>
  </form>
  <p class="hint">Vendor users are added on the Staff page with the vendor role, then linked here. They see only this vendor's jobs.</p>
</section>{{end}}{{end}}`
}

// categoryOptions is the request categories as <option> tags; the values
// are fixed words, not data.
func categoryOptions() string {
	var b strings.Builder
	for _, c := range propertyCategories {
		b.WriteString(`<option value="` + c + `">` + wordsOf(c) + `</option>`)
	}
	return b.String()
}

func init() {
	livePages["property_arrears"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/property">Properties</a> · <a href="/property/residents">Residents</a> · <a href="/property/leases">Leases</a> · <a href="/property/requests">Maintenance requests</a> · <a href="/property/vendors">Vendors</a> · <a href="/property/arrears">Arrears</a></div><h1>Arrears</h1>
<p class="hint">Leases that ended still owing. A former resident's name, contact details, documents and photos are kept while their lease is here; once it is paid or written off, they are erased after the keep-for days in Settings. The rent records stay, without a name.</p>
<section class="panel">
  {{if $d.Rows}}<table><thead><tr><th>Unit</th><th>Residents</th><th>Ended</th><th>Owes</th><th></th></tr></thead><tbody>
  {{range $d.Rows}}<tr><td>{{.Unit}}</td><td>{{.Residents}}</td><td>{{.EndedOn}}</td><td>{{.Owes}}</td>
    <td><form class="inline" method="post" action="/property/arrears/{{.LeaseID}}/write-off"><button type="submit" class="quiet">Write off</button></form></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No one owes on an ended lease.</p>{{end}}
</section>{{end}}`
}

// arrearsRow is one line of the Arrears page.
type arrearsRow struct {
	LeaseID, Unit, Residents, EndedOn, Owes string
}

type propertyArrearsView struct {
	Rows []arrearsRow
}

// propertyArrears shows the Arrears list. The server lets only the
// administrator read it.
func (h *liveHandler) propertyArrears(w http.ResponseWriter, r *http.Request, p propertyAPI, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	var v propertyArrearsView
	page := pageView{Title: "Arrears", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	list, err := p.Arrears(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = propertyMessages[propertyErrCode(err)]
		h.render(w, r, "property_arrears", page)
		return
	}
	units := map[string]string{}
	if labels, err := unitLabels(ctx, p); err == nil {
		for _, u := range labels {
			units[u.Value] = u.Label
		}
	}
	names := map[string]string{}
	if rs, err := p.PropertyResidents(ctx); err == nil {
		for _, x := range rs {
			names[x.ID] = strings.TrimSpace(x.FirstName + " " + x.LastName)
		}
	}
	for _, a := range list {
		row := arrearsRow{LeaseID: a.Lease.ID, Unit: units[a.Lease.UnitID], EndedOn: a.Lease.EndedOn, Owes: dollars(a.BalanceCents)}
		if row.Unit == "" {
			row.Unit = "An archived unit"
		}
		var who []string
		for _, id := range a.Lease.ResidentIDs {
			if n := names[id]; n != "" {
				who = append(who, n)
			}
		}
		row.Residents = strings.Join(who, ", ")
		v.Rows = append(v.Rows, row)
	}
	h.render(w, r, "property_arrears", page)
}
