//go:build !assembly || m_property

package main

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// The Residents and Leases pages: the office enrolls residents (their
// email and mobile number are how they sign in to the resident portal),
// writes a lease on a unit, starts and ends it, and keeps its ledger. The
// server decides who may do what; the pages only hide what a role cannot
// use.

// propertyPeopleAPI is what these pages ask of the server.
type propertyPeopleAPI interface {
	PropertyResidents(ctx context.Context) ([]coreclient.PropertyResident, error)
	CreatePropertyResident(ctx context.Context, r coreclient.PropertyResident) (coreclient.PropertyResident, error)
	UpdatePropertyResident(ctx context.Context, r coreclient.PropertyResident) (coreclient.PropertyResident, error)
	PropertyLeases(ctx context.Context) ([]coreclient.PropertyLease, error)
	GetPropertyLease(ctx context.Context, id string) (coreclient.PropertyLease, error)
	CreatePropertyLease(ctx context.Context, l coreclient.PropertyLease) (coreclient.PropertyLease, error)
	ActivatePropertyLease(ctx context.Context, id string) (coreclient.PropertyLease, error)
	EndPropertyLease(ctx context.Context, id, on string) (coreclient.PropertyLease, error)
	PropertyLedger(ctx context.Context, leaseID string) (coreclient.LeaseLedger, error)
	AddLeaseCharge(ctx context.Context, leaseID, kind string, cents int64, dueOn string) error
	VoidLeaseCharge(ctx context.Context, chargeID string) error
	RecordLeasePayment(ctx context.Context, leaseID, residentID string, cents int64, method string) error
}

var _ propertyPeopleAPI = (*coreclient.Client)(nil)

// Notices for these pages; the shared codes (invalid, forbidden, failed)
// are in propertyMessages.
var peopleMessages = map[string]string{
	"resident":  "Resident saved.",
	"rarchived": "Resident archived. They can no longer sign in to the resident portal.",
	"lease":     "Draft lease saved. Start it when it is signed.",
	"started":   "Lease started. Its residents can sign in to the resident portal.",
	"ended":     "Lease ended.",
	"charge":    "Charge added.",
	"voided":    "Charge voided.",
	"payment":   "Payment recorded.",
}

// The charges the office may add by hand; rent is posted by the rent job.
var chargeKinds = []string{"fee", "late_fee", "deposit", "rent", "adjustment"}

// propertyPeopleRoutes serves /property/residents... and /property/leases...;
// it reports false for any other path.
func (h *liveHandler) propertyPeopleRoutes(w http.ResponseWriter, r *http.Request, p propertyAPI) bool {
	path, post := r.URL.Path, r.Method == http.MethodPost
	q := r.URL.Query()
	notice, errMsg := peopleMessages[q.Get("notice")], propertyMessages[q.Get("error")]
	seg := strings.Split(strings.Trim(path, "/"), "/") // property, residents|leases, ...
	if len(seg) < 2 || seg[0] != "property" || seg[1] != "residents" && seg[1] != "leases" {
		return false
	}
	switch {
	case len(seg) == 2 && seg[1] == "residents" && !post:
		h.residentsPage(w, r, p, notice, errMsg)
	case len(seg) == 2 && seg[1] == "residents":
		h.residentSave(w, r, p, "")
	case len(seg) == 3 && seg[1] == "residents" && post:
		h.residentSave(w, r, p, seg[2])
	case len(seg) == 2 && !post:
		h.leasesPage(w, r, p, notice, errMsg)
	case len(seg) == 2:
		h.leaseCreate(w, r, p)
	case len(seg) == 3 && !post:
		h.leasePage(w, r, p, seg[2], notice, errMsg)
	case len(seg) >= 4 && seg[1] == "leases" && seg[3] == "deposit":
		h.depositRoutes(w, r, p, seg)
	case len(seg) >= 4 && seg[1] == "leases" && seg[3] == "documents":
		h.docsRoutes(w, r, p, seg)
	case len(seg) == 4 && post:
		h.leaseAct(w, r, p, seg[2], seg[3])
	case len(seg) == 6 && post && seg[3] == "charges" && seg[5] == "void":
		err := p.VoidLeaseCharge(r.Context(), seg[4])
		h.propertyBack(w, r, "/property/leases/"+url.PathEscape(seg[2]), err, "voided")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
	return true
}

func residentName(x coreclient.PropertyResident) string {
	if x.Erased {
		return "Former resident"
	}
	return strings.TrimSpace(x.FirstName + " " + x.LastName)
}

// canEnroll is who may add residents and leases and post to a ledger.
func canEnroll(role string) bool { return role == "admin" || role == "front_desk" }

// --- residents.

type residentRow struct {
	coreclient.PropertyResident
	Name  string
	Lease string // the unit of their current lease, if any
}

type residentsView struct {
	CanEdit   bool
	Residents []residentRow
	Former    []residentRow
	Edit      *coreclient.PropertyResident
}

func (h *liveHandler) residentsPage(w http.ResponseWriter, r *http.Request, p propertyAPI, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := residentsView{CanEdit: canEnroll(me.Role)}
	page := pageView{Title: "Residents", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	list, err := p.PropertyResidents(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = propertyMessages[propertyErrCode(err)]
		h.render(w, r, "property_residents", page)
		return
	}
	units := unitNames(ctx, p)
	current := map[string]string{}
	if leases, err := p.PropertyLeases(ctx); err == nil {
		for _, l := range leases {
			if l.Status == "active" {
				for _, id := range l.ResidentIDs {
					current[id] = units[l.UnitID]
				}
			}
		}
	}
	edit := r.URL.Query().Get("edit")
	for _, x := range list {
		row := residentRow{PropertyResident: x, Name: residentName(x), Lease: current[x.ID]}
		if x.Archived {
			v.Former = append(v.Former, row)
		} else {
			v.Residents = append(v.Residents, row)
		}
		if x.ID == edit && v.CanEdit && !x.Erased {
			e := x
			v.Edit = &e
		}
	}
	h.render(w, r, "property_residents", page)
}

// residentSave adds a resident (id empty) or saves one; "archive" on the
// form archives them.
func (h *liveHandler) residentSave(w http.ResponseWriter, r *http.Request, p propertyAPI, id string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	x := coreclient.PropertyResident{ID: id, FirstName: f("first_name"), LastName: f("last_name"), Email: f("email"),
		Phone: f("phone"), EmailOK: r.FormValue("email_ok") != "", SMSOK: r.FormValue("sms_ok") != "", Archived: r.FormValue("archive") != ""}
	var err error
	notice := "resident"
	if id == "" {
		_, err = p.CreatePropertyResident(r.Context(), x)
	} else {
		_, err = p.UpdatePropertyResident(r.Context(), x)
		if x.Archived {
			notice = "rarchived"
		}
	}
	h.propertyBack(w, r, "/property/residents", err, notice)
}

// --- leases.

// unitNames maps each unit id to "Property, unit"; empty on failure.
func unitNames(ctx context.Context, p propertyAPI) map[string]string {
	out := map[string]string{}
	if labels, err := unitLabels(ctx, p); err == nil {
		for _, u := range labels {
			out[u.Value] = u.Label
		}
	}
	return out
}

type leaseRow struct {
	coreclient.PropertyLease
	Unit, Residents, Rent string
}

type leasesView struct {
	CanEdit   bool
	Admin     bool
	Today     string
	Units     []assigneeOption
	Residents []assigneeOption
	Leases    []leaseRow
}

func (h *liveHandler) leaseRows(ctx context.Context, p propertyAPI, list []coreclient.PropertyLease) []leaseRow {
	units := unitNames(ctx, p)
	names := map[string]string{}
	if rs, err := p.PropertyResidents(ctx); err == nil {
		for _, x := range rs {
			names[x.ID] = residentName(x)
		}
	}
	var out []leaseRow
	for _, l := range list {
		row := leaseRow{PropertyLease: l, Unit: units[l.UnitID], Rent: dollars(l.RentCents)}
		if row.Unit == "" {
			row.Unit = "An archived unit"
		}
		var who []string
		for _, id := range l.ResidentIDs {
			if n := names[id]; n != "" {
				who = append(who, n)
			}
		}
		row.Residents = strings.Join(who, ", ")
		out = append(out, row)
	}
	return out
}

func (h *liveHandler) leasesPage(w http.ResponseWriter, r *http.Request, p propertyAPI, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := leasesView{CanEdit: canEnroll(me.Role), Admin: me.Role == "admin", Today: h.clock().In(h.loc).Format("2006-01-02")}
	page := pageView{Title: "Leases", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	list, err := p.PropertyLeases(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = propertyMessages[propertyErrCode(err)]
		h.render(w, r, "property_leases", page)
		return
	}
	order := map[string]int{"active": 0, "draft": 1, "ended": 2}
	sort.SliceStable(list, func(i, j int) bool { return order[list[i].Status] < order[list[j].Status] })
	v.Leases = h.leaseRows(ctx, p, list)
	if v.CanEdit {
		v.Units, _ = unitLabels(ctx, p)
		if rs, err := p.PropertyResidents(ctx); err == nil {
			for _, x := range rs {
				if !x.Archived {
					v.Residents = append(v.Residents, assigneeOption{Value: x.ID, Label: residentName(x)})
				}
			}
		}
	}
	h.render(w, r, "property_leases", page)
}

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func (h *liveHandler) leaseCreate(w http.ResponseWriter, r *http.Request, p propertyAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	rent, ok1 := parseCents(f("rent"))
	deposit, ok2 := rentCents(f("deposit"))
	day, err := strconv.Atoi(f("due_day"))
	if f("due_day") == "" {
		day, err = 1, nil
	}
	end := f("end")
	if !ok1 || !ok2 || err != nil || !validDate(f("start")) || end != "" && !validDate(end) || len(r.Form["resident_id"]) == 0 {
		redirect(w, "/property/leases?error=invalid")
		return
	}
	l, cerr := p.CreatePropertyLease(r.Context(), coreclient.PropertyLease{UnitID: f("unit_id"), ResidentIDs: r.Form["resident_id"],
		Start: f("start"), End: end, RentCents: rent, DepositCents: deposit, DueDay: day})
	if cerr != nil {
		h.propertyBack(w, r, "/property/leases", cerr, "")
		return
	}
	redirect(w, "/property/leases/"+url.PathEscape(l.ID)+"?notice=lease")
}

type ledgerChargeRow struct {
	coreclient.LeaseCharge
	Amount, KindText string
}

type ledgerPaymentRow struct {
	coreclient.LeasePayment
	Amount, Refunded, Who string
}

type leaseView struct {
	CanEdit   bool
	Admin     bool
	Today     string
	Lease     leaseRow
	Deposit   string
	Charges   []ledgerChargeRow
	Payments  []ledgerPaymentRow
	Balance   int64
	Owes      string
	Kinds     []assigneeOption
	Residents []assigneeOption
}

func (h *liveHandler) leasePage(w http.ResponseWriter, r *http.Request, p propertyAPI, id, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	l, err := p.GetPropertyLease(ctx, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rows := h.leaseRows(ctx, p, []coreclient.PropertyLease{l})
	v := leaseView{CanEdit: canEnroll(me.Role), Admin: me.Role == "admin", Today: h.clock().In(h.loc).Format("2006-01-02"),
		Lease: rows[0], Deposit: dollars(l.DepositCents)}
	for _, k := range chargeKinds {
		v.Kinds = append(v.Kinds, assigneeOption{Value: k, Label: wordsOf(k)})
	}
	names := map[string]string{}
	if rs, err := p.PropertyResidents(ctx); err == nil {
		for _, x := range rs {
			names[x.ID] = residentName(x)
		}
	}
	for _, rid := range l.ResidentIDs {
		v.Residents = append(v.Residents, assigneeOption{Value: rid, Label: names[rid]})
	}
	page := pageView{Title: "Lease", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v}
	ledger, err := p.PropertyLedger(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = propertyMessages[propertyErrCode(err)]
	}
	for _, c := range ledger.Charges {
		v.Charges = append(v.Charges, ledgerChargeRow{LeaseCharge: c, Amount: dollars(c.AmountCents), KindText: wordsOf(c.Kind)})
	}
	for _, pay := range ledger.Payments {
		v.Payments = append(v.Payments, ledgerPaymentRow{LeasePayment: pay, Amount: dollars(pay.AmountCents),
			Refunded: dollars(pay.RefundedCents), Who: names[pay.ResidentID]})
	}
	v.Balance, v.Owes = ledger.BalanceCents, dollars(ledger.BalanceCents)
	if v.Balance < 0 {
		v.Owes = dollars(-ledger.BalanceCents)
	}
	h.render(w, r, "property_lease", page)
}

// leaseAct is a lease's buttons: activate, end, charges and payments.
func (h *liveHandler) leaseAct(w http.ResponseWriter, r *http.Request, p propertyAPI, id, act string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	back := "/property/leases/" + url.PathEscape(id)
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	switch act {
	case "activate":
		_, err := p.ActivatePropertyLease(ctx, id)
		h.propertyBack(w, r, back, err, "started")
	case "end":
		if !validDate(f("on")) {
			redirect(w, back+"?error=invalid")
			return
		}
		_, err := p.EndPropertyLease(ctx, id, f("on"))
		h.propertyBack(w, r, back, err, "ended")
	case "charges":
		cents, ok := parseCents(f("amount"))
		kind := f("kind")
		if kind == "adjustment" && r.FormValue("credit") != "" {
			cents = -cents
		}
		if !ok || !validDate(f("due_on")) {
			redirect(w, back+"?error=invalid")
			return
		}
		h.propertyBack(w, r, back, p.AddLeaseCharge(ctx, id, kind, cents, f("due_on")), "charge")
	case "payments":
		cents, ok := parseCents(f("amount"))
		if m := f("method"); !ok || m != "cash" && m != "check" {
			redirect(w, back+"?error=invalid")
			return
		}
		h.propertyBack(w, r, back, p.RecordLeasePayment(ctx, id, f("resident_id"), cents, f("method")), "payment")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func init() {
	nav := `<div class="crumbs"><a href="/property">Properties</a> · <a href="/property/residents">Residents</a> · <a href="/property/leases">Leases</a> · <a href="/property/requests">Maintenance requests</a> · <a href="/property/vendors">Vendors</a> · <a href="/property/arrears">Arrears</a></div>`
	livePages["property_residents"] = `{{define "content"}}{{$d := .Data}}` + nav + `<h1>Residents</h1>
<p class="hint">A resident signs in to the resident portal with a code sent to the email or mobile number here, while they are on a started lease.</p>
{{with $d.Edit}}<section class="panel">
  <h2>Edit {{.FirstName}} {{.LastName}}</h2>
  <form class="record" method="post" action="/property/residents/{{.ID}}">
    <label>First name <input name="first_name" required maxlength="100" value="{{.FirstName}}"></label>
    <label>Last name <input name="last_name" required maxlength="100" value="{{.LastName}}"></label>
    <label>Email <input name="email" type="email" maxlength="254" value="{{.Email}}"></label>
    <label>Mobile <input name="phone" placeholder="+15555550100" value="{{.Phone}}"></label>
    <label><input type="checkbox" name="email_ok"{{if .EmailOK}} checked{{end}}> May email</label>
    <label><input type="checkbox" name="sms_ok"{{if .SMSOK}} checked{{end}}> May text</label>
    <label class="span2"><input type="checkbox" name="archive"> Archive: they no longer live here</label>
    <div class="span2"><button type="submit">Save</button> <a href="/property/residents">Cancel</a></div>
  </form>
</section>{{end}}
<section class="panel">
  <h2>Current residents</h2>
  {{if $d.Residents}}<table><thead><tr><th>Name</th><th>Email</th><th>Mobile</th><th>Unit</th>{{if $d.CanEdit}}<th></th>{{end}}</tr></thead><tbody>
  {{range $d.Residents}}<tr><td>{{.Name}}</td><td>{{.Email}}{{if and .Email (not .EmailOK)}} <span class="hint">(no email)</span>{{end}}</td><td>{{.Phone}}{{if and .Phone (not .SMSOK)}} <span class="hint">(no texts)</span>{{end}}</td>
    <td>{{if .Lease}}{{.Lease}}{{else}}<span class="hint">No started lease</span>{{end}}</td>{{if $d.CanEdit}}<td><a href="/property/residents?edit={{.ID}}">Edit</a></td>{{end}}</tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No residents yet.</p>{{end}}
</section>
{{if $d.Former}}<section class="panel">
  <h2>Former residents</h2>
  <table><thead><tr><th>Name</th><th></th></tr></thead><tbody>
  {{range $d.Former}}<tr><td>{{.Name}}</td><td><span class="pill archived">{{if .Erased}}erased{{else}}archived{{end}}</span></td></tr>
  {{end}}</tbody></table>
</section>{{end}}
{{if $d.CanEdit}}<section class="panel">
  <h2>Add a resident</h2>
  <form class="record" method="post" action="/property/residents">
    <label>First name <input name="first_name" required maxlength="100"></label>
    <label>Last name <input name="last_name" required maxlength="100"></label>
    <label>Email <input name="email" type="email" maxlength="254"></label>
    <label>Mobile <input name="phone" placeholder="+15555550100"></label>
    <label><input type="checkbox" name="email_ok" checked> May email</label>
    <label><input type="checkbox" name="sms_ok"> May text</label>
    <div class="span2"><button type="submit">Add resident</button></div>
  </form>
</section>{{end}}{{end}}`
	livePages["property_leases"] = `{{define "content"}}{{$d := .Data}}` + nav + `<h1>Leases</h1>
<section class="panel">
  {{if $d.Leases}}<table><thead><tr><th>Unit</th><th>Residents</th><th>Term</th><th>Rent</th><th>Status</th></tr></thead><tbody>
  {{range $d.Leases}}<tr><td><a href="/property/leases/{{.ID}}">{{.Unit}}</a></td><td>{{.Residents}}</td><td>{{.Start}} to {{if .End}}{{.End}}{{else}}month to month{{end}}{{if .EndedOn}}<br><span class="hint">ended {{.EndedOn}}</span>{{end}}</td><td>{{.Rent}}</td>
    <td><span class="pill {{if eq .Status "active"}}active{{else if eq .Status "draft"}}confirmed{{else}}archived{{end}}">{{if eq .Status "active"}}started{{else}}{{.Status}}{{end}}</span></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No leases yet.</p>{{end}}
</section>
{{if $d.CanEdit}}<section class="panel">
  <h2>Write a lease</h2>
  {{if and $d.Units $d.Residents}}<form class="record" method="post" action="/property/leases">
    <label>Unit <select name="unit_id" required><option value="">Pick a unit</option>{{range $d.Units}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select></label>
    <fieldset class="span2"><legend>Residents on the lease</legend>{{range $d.Residents}}<label><input type="checkbox" name="resident_id" value="{{.Value}}"> {{.Label}}</label> {{end}}</fieldset>
    <label>Starts <input name="start" type="date" required value="{{$d.Today}}"></label>
    <label>Ends <input name="end" type="date"> <span class="hint">empty for month to month</span></label>
    <label>Rent a month <input name="rent" inputmode="decimal" required placeholder="1500.00"></label>
    <label>Deposit <input name="deposit" inputmode="decimal" placeholder="1500.00"></label>
    <label>Rent due on day <input name="due_day" type="number" min="1" max="28" value="1"></label>
    <div class="span2"><button type="submit">Save draft lease</button></div>
  </form>{{else}}<p class="empty">Add a unit on a property and a resident first.</p>{{end}}
</section>{{end}}{{end}}`
	livePages["property_lease"] = `{{define "content"}}{{$d := .Data}}{{$l := $d.Lease}}` + nav + `<h1>{{$l.Unit}}</h1>
<p class="hint">{{$l.Residents}} · {{$l.Start}} to {{if $l.End}}{{$l.End}}{{else}}month to month{{end}} · rent {{$l.Rent}} due day {{$l.DueDay}} · deposit {{$d.Deposit}} · <span class="pill {{if eq $l.Status "active"}}active{{else if eq $l.Status "draft"}}confirmed{{else}}archived{{end}}">{{if eq $l.Status "active"}}started{{else}}{{$l.Status}}{{end}}</span>{{if $l.EndedOn}} {{$l.EndedOn}}{{end}}</p>
{{if $d.CanEdit}}{{if eq $l.Status "draft"}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/activate"><button type="submit">Start lease</button></form> <span class="hint">Start it once it is signed. Its residents can then use the resident portal.</span>{{end}}
{{if eq $l.Status "active"}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/end"><label>Move-out date <input name="on" type="date" required value="{{$d.Today}}"></label> <button type="submit" class="quiet">End lease</button></form>{{end}}{{end}}
<p><a href="/property/leases/{{$l.ID}}/documents">Signed lease and documents</a>{{if ne $l.Status "draft"}} · <a href="/property/leases/{{$l.ID}}/deposit">Move-out deposit statement</a>{{end}}</p>
<section class="panel">
  <h2>{{if gt $d.Balance 0}}Owes {{$d.Owes}}{{else if lt $d.Balance 0}}Credit of {{$d.Owes}}{{else}}Nothing owed{{end}}</h2>
  <h3>Charges</h3>
  {{if $d.Charges}}<table><thead><tr><th>Due</th><th>What</th><th>Amount</th>{{if $d.Admin}}<th></th>{{end}}</tr></thead><tbody>
  {{range $d.Charges}}<tr><td>{{.DueOn}}</td><td>{{.KindText}}{{if .Period}} {{.Period}}{{end}}</td><td>{{if .Voided}}<s>{{.Amount}}</s> <span class="pill archived">voided</span>{{else}}{{.Amount}}{{end}}</td>
    {{if $d.Admin}}<td>{{if not .Voided}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/charges/{{.ID}}/void"><button type="submit" class="quiet">Void</button></form>{{end}}</td>{{end}}</tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No charges yet. Rent is posted on its due day once the lease is started.</p>{{end}}
  <h3>Payments</h3>
  {{if $d.Payments}}<table><thead><tr><th>Paid by</th><th>Method</th><th>Amount</th><th>Status</th></tr></thead><tbody>
  {{range $d.Payments}}<tr><td>{{.Who}}</td><td>{{.Method}}</td><td>{{.Amount}}{{if .RefundedCents}} <span class="hint">{{.Refunded}} refunded</span>{{end}}</td><td>{{.Status}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No payments yet.</p>{{end}}
</section>
{{if and $d.CanEdit (ne $l.Status "draft")}}<section class="panel">
  <h2>Add a charge</h2>
  <form class="record" method="post" action="/property/leases/{{$l.ID}}/charges">
    <label>What <select name="kind">{{range $d.Kinds}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select></label>
    <label>Amount <input name="amount" inputmode="decimal" required placeholder="25.00"></label>
    <label>Due <input name="due_on" type="date" required value="{{$d.Today}}"></label>
    <label><input type="checkbox" name="credit"> Adjustment is a credit</label>
    <div class="span2"><button type="submit">Add charge</button></div>
  </form>
</section>
<section class="panel">
  <h2>Record a payment</h2>
  <form class="record" method="post" action="/property/leases/{{$l.ID}}/payments">
    <label>Paid by <select name="resident_id">{{range $d.Residents}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select></label>
    <label>Method <select name="method"><option value="check">Check</option><option value="cash">Cash</option></select></label>
    <label>Amount <input name="amount" inputmode="decimal" required placeholder="1500.00"></label>
    <div class="span2"><button type="submit">Record payment</button></div>
  </form>
</section>{{end}}{{end}}`
}
