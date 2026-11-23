package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The Estimates pages: Good Faith Estimates for self-pay clients (45 CFR
// 149.610), superbills, and the clinic's fee schedule and billing details.
// The server decides who may do what; these pages only hide what a role
// cannot use.

// estimatesAPI is what the Estimates pages ask of the server. It is apart
// from liveAPI so the window still runs against a server without the
// module: the pages then say it is not installed.
type estimatesAPI interface {
	Fees(ctx context.Context) ([]coreclient.Fee, error)
	PutFee(ctx context.Context, f coreclient.Fee) (coreclient.Fee, error)
	BillingIdentity(ctx context.Context) (coreclient.BillingIdentity, bool, error)
	PutBillingIdentity(ctx context.Context, b coreclient.BillingIdentity) error
	ClinicianBilling(ctx context.Context, userID string) (coreclient.ClinicianBilling, bool, error)
	PutClinicianBilling(ctx context.Context, b coreclient.ClinicianBilling) error
	SelfPay(ctx context.Context, clientID string) (bool, bool, error)
	SetSelfPay(ctx context.Context, clientID string, selfPay bool) error
	Estimates(ctx context.Context, clientID string) ([]coreclient.Estimate, error)
	IssueEstimate(ctx context.Context, clientID string, in coreclient.NewEstimate) (coreclient.Estimate, error)
	Superbills(ctx context.Context, clientID string) ([]coreclient.Superbill, error)
	IssueSuperbill(ctx context.Context, clientID string, in coreclient.NewSuperbill) (coreclient.Superbill, error)
	EstimatesDue(ctx context.Context) ([]coreclient.EstimateDue, error)
	EstimatePage(ctx context.Context, id string) ([]byte, error)
	SuperbillPage(ctx context.Context, id string) ([]byte, error)
}

var _ estimatesAPI = (*coreclient.Client)(nil)

// formLines is how many service lines the estimate and superbill forms offer.
const formLines = 6

// docFramePolicy is the window's policy plus a frame for the issued page.
const docFramePolicy = liveSecurityPolicy + "; frame-src 'self'"

// docPolicy is for the issued page itself: its own inline styles, nothing
// else, shown only inside the window.
const docPolicy = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox"

// reasonWords says what to fix, by the server's reason key.
var reasonWords = map[string]string{
	"billing_identity_missing":  "Fill in the clinic's billing details first (Estimates, Billing setup).",
	"clinician_billing_missing": "A clinician on this form has no NPI saved yet (Estimates, Billing setup).",
	"client_name":               "The client's legal name is missing from their record.",
	"client_dob":                "The client's date of birth is missing from their record.",
	"client_address":            "The client's address is missing from their record.",
	"primary_service":           "Describe the primary service.",
	"line_count":                "Add at least one service line.",
	"diagnoses":                 "Check the diagnosis codes (up to 12, like F41.1).",
	"recurring":                 "Check the recurring care: how often, how many visits, and the dates.",
	"period":                    "Check the dates the superbill covers.",
	"delivery":                  "Choose paper or electronic delivery.",
	"date":                      "Check the dates.",
	"date_of_service":           "Check each line's date.",
	"code":                      "Check the service codes.",
	"units":                     "Units must be at least 1.",
	"price":                     "Check the price.",
	"paid":                      "Check the amounts paid.",
	"npi":                       "That NPI is not valid. Check the 10 digits.",
	"tin":                       "The tax ID must be 9 digits.",
	"state":                     "Use the two-letter state.",
	"postal":                    "Check the ZIP code.",
	"place_of_service":          "Check the place of service.",
	"taxonomy":                  "Check the taxonomy code.",
	"duplicate_active":          "That appointment type or code already has an active fee.",
	"not_supersedable":          "That estimate was already replaced.",
	"required":                  "Fill in every required field.",
}

// estFriendly is friendly, with the rule to fix when the server named one.
func estFriendly(err error) string {
	var re *coreclient.ReasonError
	if errors.As(err, &re) {
		if words, ok := reasonWords[re.Reason]; ok {
			return words
		}
	}
	return friendly(err)
}

func (h *liveHandler) estimatesRoutes(w http.ResponseWriter, r *http.Request) {
	est, ok := h.api.(estimatesAPI)
	_, me := h.state()
	if !ok {
		h.render(w, r, "message", pageView{Title: "Estimates", Me: me, Nav: "estimates", Error: "Estimates is not installed."})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/estimates"), "/")
	parts := strings.Split(rest, "/")
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case rest == "style.css" && get:
		serveBytes(w, r, "text/css; charset=utf-8", []byte(estimatesCSS))
	case rest == "" && get:
		h.estimatesDue(w, r, est, me)
	case rest == "billing" && get:
		h.billingPage(w, r, est, me, "", r.URL.Query().Get("notice"))
	case len(parts) == 2 && parts[0] == "billing" && r.Method == http.MethodPost:
		h.billingAction(w, r, est, me, parts[1])
	case len(parts) == 2 && parts[0] == "client" && get:
		h.estClientPage(w, r, est, me, parts[1], "", r.URL.Query().Get("notice"))
	case len(parts) == 3 && parts[0] == "client" && r.Method == http.MethodPost:
		h.estClientAction(w, r, est, me, parts[1], parts[2])
	case len(parts) == 3 && parts[0] == "view" && get:
		h.estDocFrame(w, r, me, parts[1], parts[2])
	case len(parts) == 3 && parts[0] == "doc" && get:
		h.estDoc(w, r, est, parts[1], parts[2])
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// estFail shows an error, or the sign-in page when the session is gone.
func (h *liveHandler) estFail(w http.ResponseWriter, r *http.Request, me coreclient.Me, err error) {
	if h.signedOutOn(err) {
		h.render(w, r, "signin", pageView{Title: "Sign in", Error: friendly(err), Data: h.prefill()})
		return
	}
	h.render(w, r, "message", pageView{Title: "Estimates", Me: me, Nav: "estimates", Error: estFriendly(err)})
}

// money shows cents as dollars.
func money(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	s := "$" + strconv.FormatInt(cents/100, 10) + "." + strconv.FormatInt(cents%100/10, 10) + strconv.FormatInt(cents%10, 10)
	if neg {
		return "-" + s
	}
	return s
}

// parseCents reads dollars ("170", "170.5", "170.00", "$1,170.00") as cents.
func parseCents(s string) (int64, bool) {
	s = strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(s), "$"), ",", "")
	if s == "" {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 2 || whole == "" && frac == "" {
		return 0, false
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err1 := strconv.ParseInt(nonEmpty(whole), 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if err1 != nil || err2 != nil || w < 0 || f < 0 || w > 10_000_000 {
		return 0, false
	}
	return w*100 + f, true
}

func nonEmpty(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

// --- the "estimate due" list.

type dueRow struct {
	coreclient.EstimateDue
	Client, Type string
}

type dueView struct {
	Rows    []dueRow
	Overdue int
}

func (h *liveHandler) estimatesDue(w http.ResponseWriter, r *http.Request, est estimatesAPI, me coreclient.Me) {
	ctx := r.Context()
	items, err := est.EstimatesDue(ctx)
	if err != nil {
		h.estFail(w, r, me, err)
		return
	}
	names := map[string]string{}
	if list, err := h.api.Clients(ctx); err == nil {
		for _, c := range list {
			names[c.ID] = c.Label()
		}
	}
	types := map[string]string{}
	if list, err := h.api.AppointmentTypes(ctx); err == nil {
		for _, t := range list {
			types[t.ID] = t.Name
		}
	}
	v := dueView{}
	for _, it := range items {
		row := dueRow{EstimateDue: it, Client: names[it.ClientID], Type: types[it.TypeID]}
		if row.Client == "" {
			row.Client = "Client"
		}
		if it.Overdue {
			v.Overdue++
		}
		v.Rows = append(v.Rows, row)
	}
	h.render(w, r, "estimates_due", pageView{Title: "Estimates", Me: me, Nav: "estimates", Notice: r.URL.Query().Get("notice"), Data: v})
}

// --- one client's estimates and superbills.

type estRow struct {
	coreclient.Estimate
	Total, Issued string
}

type sbRow struct {
	coreclient.Superbill
	Total, Paid, Issued string
}

type feeChoice struct {
	ID, Label string
}

type lineForm struct {
	N                          int
	Fee, Clinician, Date, Paid string
	Units                      string
}

type estClientView struct {
	ClientID, ClientName string
	SelfPay, SelfPaySet  bool
	Estimates            []estRow
	Superbills           []sbRow
	Fees                 []feeChoice
	Clinicians           []coreclient.Staff
	Lines                []lineForm
	CanDiagnose          bool // front desk issues without diagnosis codes
	CanSuperbill         bool
	ScheduledOn          string
	Supersedes           string
}

func (h *liveHandler) estClientPage(w http.ResponseWriter, r *http.Request, est estimatesAPI, me coreclient.Me, clientID, errMsg, notice string) {
	ctx := r.Context()
	rec, err := h.api.GetClient(ctx, clientID)
	if err != nil {
		h.estFail(w, r, me, err)
		return
	}
	v := estClientView{ClientID: clientID, ClientName: rec.LegalName, CanDiagnose: me.Role != "front_desk",
		CanSuperbill: me.Role != "front_desk", ScheduledOn: r.URL.Query().Get("date"), Supersedes: r.URL.Query().Get("replace")}
	if v.SelfPay, v.SelfPaySet, err = est.SelfPay(ctx, clientID); err != nil {
		h.estFail(w, r, me, err)
		return
	}
	// Unset, the server answers: self-pay, unless claims will be filed.
	list, err := est.Estimates(ctx, clientID)
	if err != nil {
		h.estFail(w, r, me, err)
		return
	}
	for _, e := range list {
		row := estRow{Estimate: e, Total: money(e.TotalCents)}
		if e.IssuedAt != nil {
			row.Issued = e.IssuedAt.In(h.loc).Format("2 Jan 2006")
		}
		v.Estimates = append(v.Estimates, row)
	}
	if v.CanSuperbill {
		sbs, err := est.Superbills(ctx, clientID)
		if err != nil {
			h.estFail(w, r, me, err)
			return
		}
		for _, s := range sbs {
			row := sbRow{Superbill: s, Total: money(s.TotalCents), Paid: money(s.TotalPaidCents)}
			if s.IssuedAt != nil {
				row.Issued = s.IssuedAt.In(h.loc).Format("2 Jan 2006")
			}
			v.Superbills = append(v.Superbills, row)
		}
	}
	if fees, err := est.Fees(ctx); err == nil {
		for _, f := range fees {
			if f.Active {
				v.Fees = append(v.Fees, feeChoice{ID: f.ID, Label: f.Code + " " + f.Label + " (" + money(f.PriceCents) + ")"})
			}
		}
	}
	if staff, err := h.api.Staff(ctx); err == nil {
		for _, s := range staff {
			if s.Role == "clinician" {
				v.Clinicians = append(v.Clinicians, s)
			}
		}
	}
	for i := 0; i < formLines; i++ {
		l := lineForm{N: i, Units: "1"}
		if i == 0 {
			l.Date = v.ScheduledOn
			if me.Role == "clinician" {
				l.Clinician = me.UserID
			}
		}
		v.Lines = append(v.Lines, l)
	}
	h.render(w, r, "estimates_client", pageView{Title: "Estimates", Me: me, Nav: "estimates", Error: errMsg, Notice: notice, Data: v})
}

// formServiceLines reads the line rows that have a fee chosen. A row with
// a fee but a bad date or units is an error.
func formServiceLines(r *http.Request, fees map[string]coreclient.Fee, pos string, diagnoses int, superbill bool) ([]coreclient.EstimateLine, string) {
	var lines []coreclient.EstimateLine
	var ptrs []int
	for i := 1; i <= diagnoses && i <= 4; i++ {
		ptrs = append(ptrs, i)
	}
	for i := 0; i < formLines; i++ {
		p := "line" + strconv.Itoa(i) + "_"
		feeID := r.FormValue(p + "fee")
		if feeID == "" {
			continue
		}
		f, ok := fees[feeID]
		if !ok {
			return nil, "Choose a service from the fee schedule."
		}
		units, err := strconv.Atoi(strings.TrimSpace(r.FormValue(p + "units")))
		if err != nil || units < 1 || units > 99 {
			return nil, reasonWords["units"]
		}
		date := strings.TrimSpace(r.FormValue(p + "date"))
		if date == "" {
			return nil, reasonWords["date_of_service"]
		}
		l := coreclient.EstimateLine{RenderingClinicianID: r.FormValue(p + "clinician"), DateOfService: date, Code: f.Code,
			Modifiers: []string{}, Label: f.Label, Units: units, ChargeCents: f.PriceCents * int64(units),
			PlaceOfService: pos, DiagPointers: append([]int{}, ptrs...)}
		if superbill {
			if paid := strings.TrimSpace(r.FormValue(p + "paid")); paid != "" {
				c, ok := parseCents(paid)
				if !ok {
					return nil, reasonWords["paid"]
				}
				l.PaidCents = c
			}
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return nil, reasonWords["line_count"]
	}
	return lines, ""
}

// formDiagnoses reads comma- or space-separated codes.
func formDiagnoses(s string) []string {
	out := []string{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		out = append(out, strings.ToUpper(f))
	}
	return out
}

func (h *liveHandler) estClientAction(w http.ResponseWriter, r *http.Request, est estimatesAPI, me coreclient.Me, clientID, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	back := "/estimates/client/" + url.PathEscape(clientID)
	switch action {
	case "selfpay":
		if err := est.SetSelfPay(ctx, clientID, r.FormValue("self_pay") == "yes"); err != nil {
			h.estClientPage(w, r, est, me, clientID, estFriendly(err), "")
			return
		}
		redirect(w, back+"?notice=Saved.")
	case "estimate", "superbill":
		fees := map[string]coreclient.Fee{}
		list, err := est.Fees(ctx)
		if err != nil {
			h.estClientPage(w, r, est, me, clientID, estFriendly(err), "")
			return
		}
		for _, f := range list {
			if f.Active {
				fees[f.ID] = f
			}
		}
		pos := "11"
		if b, set, err := est.BillingIdentity(ctx); err == nil && set && b.DefaultPOS != "" {
			pos = b.DefaultPOS
		}
		diagnoses := formDiagnoses(r.FormValue("diagnoses"))
		lines, msg := formServiceLines(r, fees, pos, len(diagnoses), action == "superbill")
		if msg != "" {
			h.estClientPage(w, r, est, me, clientID, msg, "")
			return
		}
		if action == "superbill" {
			_, err = est.IssueSuperbill(ctx, clientID, coreclient.NewSuperbill{PeriodFrom: r.FormValue("period_from"),
				PeriodTo: r.FormValue("period_to"), Diagnoses: diagnoses, Lines: lines})
		} else {
			in := coreclient.NewEstimate{PrimaryService: strings.TrimSpace(r.FormValue("primary_service")),
				ScheduledOn: r.FormValue("scheduled_on"), Diagnoses: diagnoses, Lines: lines,
				Delivery: r.FormValue("delivery"), SupersedesID: r.FormValue("supersedes_id")}
			if every := r.FormValue("every"); every != "" {
				count, _ := strconv.Atoi(r.FormValue("count"))
				in.Recurring = &coreclient.Recurring{Every: every, Count: count, From: r.FormValue("from"), To: r.FormValue("to")}
			}
			_, err = est.IssueEstimate(ctx, clientID, in)
		}
		if err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			h.estClientPage(w, r, est, me, clientID, estFriendly(err), "")
			return
		}
		redirect(w, back+"?notice=Issued.")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// --- an issued document.

type docView struct {
	Kind, ID, ClientID string
}

// estDocFrame shows an issued page inside the window, in a sandboxed frame.
func (h *liveHandler) estDocFrame(w http.ResponseWriter, r *http.Request, me coreclient.Me, kind, id string) {
	if kind != "estimate" && kind != "superbill" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	w.Header().Set("Content-Security-Policy", docFramePolicy)
	title := "Good Faith Estimate"
	if kind == "superbill" {
		title = "Superbill"
	}
	h.render(w, r, "estimates_doc", pageView{Title: title, Me: me, Nav: "estimates",
		Data: docView{Kind: kind, ID: id, ClientID: r.URL.Query().Get("client")}})
}

// estDoc serves the issued page exactly as issued.
func (h *liveHandler) estDoc(w http.ResponseWriter, r *http.Request, est estimatesAPI, kind, id string) {
	var page []byte
	var err error
	switch kind {
	case "estimate":
		page, err = est.EstimatePage(r.Context(), id)
	case "superbill":
		page, err = est.SuperbillPage(r.Context(), id)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		h.signedOutOn(err)
		writePlain(w, http.StatusNotFound, estFriendly(err)+"\n")
		return
	}
	w.Header().Set("Content-Security-Policy", docPolicy)
	serveBytes(w, r, "text/html; charset=utf-8", page)
}

// --- the fee schedule and billing details.

type feeRow struct {
	coreclient.Fee
	Price, Type string
}

type clinicianRow struct {
	coreclient.ClinicianBilling
	Name string
	Set  bool
}

type billingView struct {
	IsAdmin     bool
	Fees        []feeRow
	Types       []coreclient.AppointmentType
	Identity    coreclient.BillingIdentity
	IdentitySet bool
	Clinicians  []clinicianRow
}

func (h *liveHandler) billingPage(w http.ResponseWriter, r *http.Request, est estimatesAPI, me coreclient.Me, errMsg, notice string) {
	ctx := r.Context()
	v := billingView{IsAdmin: me.Role == "admin"}
	fees, err := est.Fees(ctx)
	if err != nil {
		h.estFail(w, r, me, err)
		return
	}
	types, _ := h.api.AppointmentTypes(ctx)
	v.Types = types
	names := map[string]string{}
	for _, t := range types {
		names[t.ID] = t.Name
	}
	for _, f := range fees {
		v.Fees = append(v.Fees, feeRow{Fee: f, Price: money(f.PriceCents), Type: names[f.AppointmentTypeID]})
	}
	sort.SliceStable(v.Fees, func(i, j int) bool { return v.Fees[i].Code < v.Fees[j].Code })
	if v.IsAdmin {
		if v.Identity, v.IdentitySet, err = est.BillingIdentity(ctx); err != nil {
			h.estFail(w, r, me, err)
			return
		}
	}
	if staff, err := h.api.Staff(ctx); err == nil {
		for _, s := range staff {
			if s.Role != "clinician" || (!v.IsAdmin && s.ID != me.UserID) {
				continue
			}
			c, set, err := est.ClinicianBilling(ctx, s.ID)
			if err != nil {
				continue
			}
			c.UserID = s.ID
			v.Clinicians = append(v.Clinicians, clinicianRow{ClinicianBilling: c, Name: s.DisplayName, Set: set})
		}
	}
	h.render(w, r, "estimates_billing", pageView{Title: "Billing setup", Me: me, Nav: "estimates", Error: errMsg, Notice: notice, Data: v})
}

func (h *liveHandler) billingAction(w http.ResponseWriter, r *http.Request, est estimatesAPI, me coreclient.Me, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	var err error
	switch action {
	case "fee":
		price, ok := parseCents(r.FormValue("price"))
		units, uerr := strconv.Atoi(nonEmpty(strings.TrimSpace(r.FormValue("units"))))
		if !ok || uerr != nil {
			h.billingPage(w, r, est, me, reasonWords["price"], "")
			return
		}
		_, err = est.PutFee(ctx, coreclient.Fee{ID: r.FormValue("id"), AppointmentTypeID: r.FormValue("appointment_type_id"),
			Code: strings.TrimSpace(r.FormValue("code")), Label: strings.TrimSpace(r.FormValue("label")), PriceCents: price,
			DefaultUnits: units, Active: r.FormValue("active") != "no"})
	case "identity":
		err = est.PutBillingIdentity(ctx, coreclient.BillingIdentity{LegalName: strings.TrimSpace(r.FormValue("legal_name")),
			NPI: strings.TrimSpace(r.FormValue("npi")), TIN: strings.TrimSpace(r.FormValue("tin")),
			AddressLine1: strings.TrimSpace(r.FormValue("address_line1")), AddressLine2: strings.TrimSpace(r.FormValue("address_line2")),
			City: strings.TrimSpace(r.FormValue("city")), State: strings.ToUpper(strings.TrimSpace(r.FormValue("state"))),
			Postal: strings.TrimSpace(r.FormValue("postal")), Phone: strings.TrimSpace(r.FormValue("phone")),
			DefaultPOS: r.FormValue("default_pos")})
	case "clinician":
		err = est.PutClinicianBilling(ctx, coreclient.ClinicianBilling{UserID: r.FormValue("user_id"),
			NPI: strings.TrimSpace(r.FormValue("npi")), LicenceType: strings.TrimSpace(r.FormValue("licence_type")),
			LicenceState: strings.ToUpper(strings.TrimSpace(r.FormValue("licence_state"))), Taxonomy: strings.TrimSpace(r.FormValue("taxonomy"))})
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		if h.signedOutOn(err) {
			redirect(w, "/signin")
			return
		}
		h.billingPage(w, r, est, me, estFriendly(err), "")
		return
	}
	redirect(w, "/estimates/billing?notice=Saved.")
}
