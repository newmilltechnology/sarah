//go:build !assembly || m_construction

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The construction pages: job sites and their emergency information, site
// logs, daily safety checks and the crew board. They ask the server's
// construction routes, which answer 404 when the server does not carry the
// module; the pages then say construction is off. The server decides who
// may see and change what; the pages only show what it answers. Logs,
// checks and notes can name people: the pages show them and keep them
// nowhere.

// constructionAPI is what the construction pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type constructionAPI interface {
	SiteLists(ctx context.Context) (coreclient.SiteLists, error)
	JobSites(ctx context.Context) ([]coreclient.JobSite, error)
	JobSite(ctx context.Context, id string) (coreclient.JobSite, error)
	CreateJobSite(ctx context.Context, in coreclient.SiteInput) (coreclient.JobSite, error)
	UpdateJobSite(ctx context.Context, id string, in coreclient.SiteInput) (coreclient.JobSite, error)
	SetSiteLeads(ctx context.Context, id string, leads []coreclient.SiteLead) (coreclient.JobSite, error)
	SiteLogs(ctx context.Context, siteID, from, to string, limit int) ([]coreclient.SiteLog, error)
	SiteLog(ctx context.Context, id string) (coreclient.SiteLog, error)
	CreateSiteLog(ctx context.Context, in coreclient.SiteLogInput) (coreclient.SiteLog, error)
	UpdateSiteLog(ctx context.Context, id string, in coreclient.SiteLogInput) (coreclient.SiteLog, error)
	SiteLogRevisions(ctx context.Context, id string) ([]coreclient.SiteLogRevision, error)
	SafetyChecks(ctx context.Context, siteID string) ([]coreclient.SafetyCheck, error)
	SafetyCheck(ctx context.Context, id string) (coreclient.SafetyCheck, error)
	FileSafetyCheck(ctx context.Context, in coreclient.SafetyCheckInput) (coreclient.SafetyCheck, error)
	ClearHazard(ctx context.Context, id string) error
	PostBoardNote(ctx context.Context, siteID, text string) error
	RemoveBoardNote(ctx context.Context, id string) error
	CrewBoard(ctx context.Context, siteID string) (coreclient.CrewBoard, error)
}

var _ constructionAPI = (*coreclient.Client)(nil)

const conOff = "Construction is off on this server."

// Notices chosen by a code in the address, never by text from it.
var conNotices = map[string]string{
	"site":    "Site saved.",
	"leads":   "Supervisors and safety reps saved.",
	"draft":   "Log kept as a draft. Only you see it until you save it.",
	"saved":   "Log saved. The office can read it now.",
	"check":   "Safety check filed.",
	"report":  "Safety check filed. Each person involved files an incident report today, in Forms.",
	"cleared": "Hazard cleared.",
	"posted":  "Note posted.",
	"removed": "Note taken down.",
}

// Limits the pages check before asking the server, which checks them again.
const (
	conMaxName    = 120
	conMaxShort   = 500
	conMaxLong    = 4000
	conMaxNote    = 1000
	conMaxTools   = 30
	conHazardRows = 6
)

var (
	conIDRE   = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
	conDateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// conIncidentText says each incident kind in words.
var conIncidentText = map[string]string{
	"none":       "Nothing happened",
	"close_call": "Close call",
	"first_aid":  "First aid",
	"injury":     "Injury",
	"damage":     "Damage to property or equipment",
}

// conPositionText says each site position in words.
var conPositionText = map[string]string{"supervisor": "Supervisor", "safety_rep": "Safety rep"}

func (h *liveHandler) conAPI() (constructionAPI, bool) {
	c, ok := h.api.(constructionAPI)
	return c, ok
}

func conIsOff(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// conFriendly says a refusal in the module's words.
func conFriendly(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) && api.Status == http.StatusConflict {
		return "Someone changed this since the page was read, or it cannot go back. Open it again."
	}
	return friendly(err)
}

func conBack(base string, q url.Values, notice string) string {
	v := url.Values{}
	for k, x := range q {
		v[k] = x
	}
	if notice != "" {
		v.Set("notice", notice)
	}
	if len(v) == 0 {
		return base
	}
	return base + "?" + v.Encode()
}

func conID(s string) string {
	if conIDRE.MatchString(s) {
		return s
	}
	return ""
}

func conDate(s string) string {
	if conDateRE.MatchString(s) {
		return s
	}
	return ""
}

func tooLong(s string, n int) bool { return len([]rune(s)) > n }

// conRoutes serves /sites, /site-logs, /safety and /board.
func (h *liveHandler) conRoutes(w http.ResponseWriter, r *http.Request) {
	c, ok := h.conAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Construction", Me: me, Nav: "sites", Error: conOff})
		return
	}
	post := r.Method == http.MethodPost
	if post {
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
	}
	notice := conNotices[r.URL.Query().Get("notice")]
	path := r.URL.Path
	first, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch first {
	case "sites":
		switch {
		case rest == "" && !post:
			h.sitesPage(w, r, c, notice, "", nil)
		case rest == "" && post:
			h.siteCreate(w, r, c)
		default:
			id, action, _ := strings.Cut(rest, "/")
			if conID(id) == "" {
				writePlain(w, http.StatusNotFound, "not found\n")
				return
			}
			switch {
			case action == "" && !post:
				h.sitePage(w, r, c, id, notice, "")
			case action == "" && post:
				h.siteUpdate(w, r, c, id)
			case action == "leads" && post:
				h.siteLeads(w, r, c, id)
			default:
				writePlain(w, http.StatusNotFound, "not found\n")
			}
		}
	case "site-logs":
		switch {
		case rest == "" && !post:
			h.logsPage(w, r, c, notice)
		case rest == "" && post:
			h.logSave(w, r, c, "")
		case rest == "new" && !post:
			h.logForm(w, r, c, nil, coreclient.SiteLogInput{SiteID: conID(r.URL.Query().Get("site")), Date: h.today()}, "")
		case conID(rest) != "" && !post:
			h.logPage(w, r, c, rest, notice, "")
		case conID(rest) != "" && post:
			h.logSave(w, r, c, rest)
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	case "safety":
		switch {
		case rest == "" && !post:
			h.checksPage(w, r, c, notice)
		case rest == "" && post:
			h.checkFile(w, r, c)
		case rest == "new" && !post:
			h.checkForm(w, r, c, coreclient.SafetyCheckInput{SiteID: conID(r.URL.Query().Get("site")), Date: h.today(), Incident: "none"}, "")
		case strings.HasPrefix(rest, "hazards/") && strings.HasSuffix(rest, "/clear") && post:
			h.hazardClear(w, r, c, strings.TrimSuffix(strings.TrimPrefix(rest, "hazards/"), "/clear"))
		case conID(rest) != "" && !post:
			h.checkPage(w, r, c, rest, notice, "")
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	case "board":
		switch {
		case rest == "" && !post:
			h.boardPage(w, r, c, conID(r.URL.Query().Get("site")), notice, "")
		case rest == "notes" && post:
			h.boardPost(w, r, c)
		case strings.HasPrefix(rest, "notes/") && strings.HasSuffix(rest, "/remove") && post:
			h.boardRemove(w, r, c, strings.TrimSuffix(strings.TrimPrefix(rest, "notes/"), "/remove"))
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func (h *liveHandler) today() string { return h.clock().In(h.loc).Format("2006-01-02") }

// conFail answers an error from the server: signed out, off, or refused.
func (h *liveHandler) conFail(w http.ResponseWriter, r *http.Request, nav string, err error) {
	if h.signedOutOn(err) {
		h.fail(w, r, err)
		return
	}
	_, me := h.state()
	msg := conFriendly(err)
	if conIsOff(err) && nav != "" {
		msg = conOff
	}
	h.render(w, r, "message", pageView{Title: "Construction", Me: me, Nav: nav, Error: msg})
}

// conNames reads the names the pages show: people by id, sites by id.
type conNames struct {
	people map[string]string
	sites  map[string]string
	list   []coreclient.JobSite
	staff  []coreclient.Staff
}

func (n conNames) person(id string) string {
	if s, ok := n.people[id]; ok {
		return s
	}
	return "Someone no longer on staff"
}

func (n conNames) site(id string) string {
	if s, ok := n.sites[id]; ok {
		return s
	}
	return "A site"
}

func (h *liveHandler) conNames(ctx context.Context, c constructionAPI) (conNames, error) {
	n := conNames{people: map[string]string{}, sites: map[string]string{}}
	sites, err := c.JobSites(ctx)
	if err != nil {
		return n, err
	}
	staff, err := h.api.Staff(ctx)
	if err != nil {
		return n, err
	}
	for _, s := range staff {
		n.people[s.ID] = s.DisplayName
	}
	sort.SliceStable(sites, func(i, j int) bool { return sites[i].Name < sites[j].Name })
	for _, s := range sites {
		n.sites[s.ID] = s.Name
	}
	n.list, n.staff = sites, staff
	return n, nil
}

type siteOption struct {
	ID, Name string
	Selected bool
	Closed   bool
}

func (n conNames) options(selected string, activeOnly bool) []siteOption {
	var out []siteOption
	for _, s := range n.list {
		if activeOnly && s.Status != "active" && s.ID != selected {
			continue
		}
		out = append(out, siteOption{ID: s.ID, Name: s.Name, Selected: s.ID == selected, Closed: s.Status != "active"})
	}
	return out
}

// ---- Sites ----

type sitesView struct {
	Admin  bool
	Active []coreclient.JobSite
	Closed []coreclient.JobSite
	Form   coreclient.SiteInput
}

func (h *liveHandler) sitesPage(w http.ResponseWriter, r *http.Request, c constructionAPI, notice, errMsg string, form *coreclient.SiteInput) {
	_, me := h.state()
	sites, err := c.JobSites(r.Context())
	if err != nil {
		h.conFail(w, r, "sites", err)
		return
	}
	v := sitesView{Admin: conOffice(me)}
	sort.SliceStable(sites, func(i, j int) bool { return sites[i].Name < sites[j].Name })
	for _, s := range sites {
		if s.Status == "active" {
			v.Active = append(v.Active, s)
		} else {
			v.Closed = append(v.Closed, s)
		}
	}
	if form != nil {
		v.Form = *form
	}
	h.render(w, r, "sites", pageView{Title: "Sites", Me: me, Nav: "sites", Notice: notice, Error: errMsg, Data: v})
}

func siteFromForm(r *http.Request) coreclient.SiteInput {
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	return coreclient.SiteInput{Name: f("name"), Status: f("status"), Info: coreclient.SiteInfo{
		Address: f("address"), GPS: f("gps"), Hospital: f("hospital"), HospitalAddress: f("hospital_address"),
		HospitalPhone: f("hospital_phone"), Cell: f("cell"), Notes: f("notes")}}
}

func siteCheck(in coreclient.SiteInput) string {
	switch {
	case in.Name == "":
		return "Give the site a name."
	case tooLong(in.Name, conMaxName):
		return "A site name is up to 120 characters."
	case tooLong(in.Info.Notes, conMaxLong):
		return "Notes are up to 4000 characters."
	}
	for _, s := range []string{in.Info.Address, in.Info.GPS, in.Info.Hospital, in.Info.HospitalAddress, in.Info.HospitalPhone, in.Info.Cell} {
		if tooLong(s, conMaxShort) {
			return "Each line is up to 500 characters."
		}
	}
	return ""
}

func (h *liveHandler) siteCreate(w http.ResponseWriter, r *http.Request, c constructionAPI) {
	in := siteFromForm(r)
	in.Status = ""
	if msg := siteCheck(in); msg != "" {
		h.sitesPage(w, r, c, "", msg, &in)
		return
	}
	s, err := c.CreateJobSite(r.Context(), in)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.sitesPage(w, r, c, "", conFriendly(err), &in)
		return
	}
	redirect(w, "/sites/"+url.PathEscape(s.ID)+"?notice=site")
}

type leadRow struct {
	UserID, Name, Position string
}

type siteView struct {
	Admin     bool
	Site      coreclient.JobSite
	Leads     []leadRow
	Staff     []coreclient.Staff
	Positions map[string]string
}

func (h *liveHandler) sitePage(w http.ResponseWriter, r *http.Request, c constructionAPI, id, notice, errMsg string) {
	_, me := h.state()
	s, err := c.JobSite(r.Context(), id)
	if err != nil {
		h.conFail(w, r, "sites", err)
		return
	}
	v := siteView{Admin: conOffice(me), Site: s, Positions: conPositionText}
	if v.Admin {
		if v.Staff, err = h.api.Staff(r.Context()); err != nil {
			h.conFail(w, r, "sites", err)
			return
		}
	}
	names := map[string]string{}
	for _, p := range v.Staff {
		names[p.ID] = p.DisplayName
	}
	for _, l := range s.Leads {
		n := names[l.UserID]
		if n == "" {
			n = "Staff member"
		}
		v.Leads = append(v.Leads, leadRow{UserID: l.UserID, Name: n, Position: conPositionText[l.Position]})
	}
	h.render(w, r, "site", pageView{Title: s.Name, Me: me, Nav: "sites", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) siteUpdate(w http.ResponseWriter, r *http.Request, c constructionAPI, id string) {
	in := siteFromForm(r)
	if in.Status != "active" && in.Status != "closed" {
		in.Status = "active"
	}
	if msg := siteCheck(in); msg != "" {
		h.sitePage(w, r, c, id, "", msg)
		return
	}
	// The customer link is kept as it is.
	if cur, err := c.JobSite(r.Context(), id); err == nil {
		in.CustomerID = cur.CustomerID
	}
	if _, err := c.UpdateJobSite(r.Context(), id, in); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.sitePage(w, r, c, id, "", conFriendly(err))
		return
	}
	redirect(w, "/sites/"+url.PathEscape(id)+"?notice=site")
}

// siteLeads reads the leads form: one row per staff member, each with a
// position or none.
func (h *liveHandler) siteLeads(w http.ResponseWriter, r *http.Request, c constructionAPI, id string) {
	var leads []coreclient.SiteLead
	for _, uid := range r.Form["user"] {
		if conID(uid) == "" {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		pos := r.FormValue("pos_" + uid)
		if pos == "" {
			continue
		}
		if _, ok := conPositionText[pos]; !ok {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		leads = append(leads, coreclient.SiteLead{UserID: uid, Position: pos})
	}
	if _, err := c.SetSiteLeads(r.Context(), id, leads); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.sitePage(w, r, c, id, "", conFriendly(err))
		return
	}
	redirect(w, "/sites/"+url.PathEscape(id)+"?notice=leads")
}

// ---- Site logs ----

type logRow struct {
	ID, Date, Site, Author, Status string
	Mine                           bool
}

type logsView struct {
	Sites    []siteOption
	Site     string
	From, To string
	Rows     []logRow
}

func (h *liveHandler) logsPage(w http.ResponseWriter, r *http.Request, c constructionAPI, notice string) {
	_, me := h.state()
	ctx := r.Context()
	q := r.URL.Query()
	site, from, to := conID(q.Get("site")), conDate(q.Get("from")), conDate(q.Get("to"))
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	logs, err := c.SiteLogs(ctx, site, from, to, 200)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	v := logsView{Sites: n.options(site, false), Site: site, From: from, To: to}
	for _, l := range logs {
		v.Rows = append(v.Rows, logRow{ID: l.ID, Date: l.Date, Site: n.site(l.SiteID), Author: n.person(l.AuthorID), Status: l.Status,
			Mine: l.AuthorID == me.UserID})
	}
	h.render(w, r, "sitelogs", pageView{Title: "Site logs", Me: me, Nav: "site-logs", Notice: notice, Data: v})
}

type tapOption struct {
	Value    string
	Selected bool
}

func taps(list, chosen []string) []tapOption {
	on := map[string]bool{}
	for _, c := range chosen {
		on[c] = true
	}
	out := make([]tapOption, 0, len(list))
	for _, x := range list {
		out = append(out, tapOption{Value: x, Selected: on[x]})
	}
	return out
}

type logFormView struct {
	ID      string
	Sites   []siteOption
	Weather []tapOption
	In      coreclient.SiteLogInput
	Tools   string
	Saved   bool
	Today   string
}

func (h *liveHandler) logForm(w http.ResponseWriter, r *http.Request, c constructionAPI, cur *coreclient.SiteLog, in coreclient.SiteLogInput, errMsg string) {
	_, me := h.state()
	ctx := r.Context()
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	lists, err := c.SiteLists(ctx)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	v := logFormView{Sites: n.options(in.SiteID, true), Weather: taps(lists.Weather, in.Weather), In: in,
		Tools: strings.Join(in.Text.Tools, "\n"), Today: h.today()}
	title := "New site log"
	if cur != nil {
		v.ID, v.Saved, title = cur.ID, cur.Status == "saved", "Site log"
	}
	h.render(w, r, "sitelogform", pageView{Title: title, Me: me, Nav: "site-logs", Error: errMsg, Data: v})
}

func logFromForm(r *http.Request) coreclient.SiteLogInput {
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	var tools []string
	for _, line := range strings.Split(r.FormValue("tools"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			tools = append(tools, t)
		}
	}
	status := "draft"
	if r.FormValue("save") == "saved" {
		status = "saved"
	}
	return coreclient.SiteLogInput{SiteID: conID(f("site")), Date: f("date"), Status: status, Weather: r.Form["weather"],
		Text: coreclient.SiteLogText{OnSite: f("on_site"), Work: f("work"), Materials: f("materials"), Visitors: f("visitors"),
			Delays: f("delays"), Tools: tools, Tomorrow: f("tomorrow"), CrewNote: f("crew_note")}}
}

func logCheck(in coreclient.SiteLogInput) string {
	switch {
	case in.SiteID == "":
		return "Pick the site."
	case conDate(in.Date) == "":
		return "Pick the day."
	case len(in.Text.Tools) > conMaxTools:
		return "Up to 30 tools for repair on one log."
	}
	for _, s := range []string{in.Text.OnSite, in.Text.Work, in.Text.Materials, in.Text.Visitors, in.Text.Delays, in.Text.Tomorrow, in.Text.CrewNote} {
		if tooLong(s, conMaxLong) {
			return "Each box is up to 4000 characters."
		}
	}
	for _, t := range in.Text.Tools {
		if tooLong(t, conMaxShort) {
			return "Each tool line is up to 500 characters."
		}
	}
	return ""
}

func (h *liveHandler) logSave(w http.ResponseWriter, r *http.Request, c constructionAPI, id string) {
	in := logFromForm(r)
	var cur *coreclient.SiteLog
	if id != "" {
		l, err := c.SiteLog(r.Context(), id)
		if err != nil {
			h.conFail(w, r, "site-logs", err)
			return
		}
		cur = &l
		in.SiteID, in.Date = l.SiteID, l.Date
		in.Version = l.Version
		if v := r.FormValue("version"); v != "" && v != strconv.Itoa(l.Version) {
			h.logForm(w, r, c, cur, in, conFriendly(&coreclient.APIError{Status: http.StatusConflict}))
			return
		}
	}
	if msg := logCheck(in); msg != "" {
		h.logForm(w, r, c, cur, in, msg)
		return
	}
	var err error
	var saved coreclient.SiteLog
	if id == "" {
		saved, err = c.CreateSiteLog(r.Context(), in)
	} else {
		saved, err = c.UpdateSiteLog(r.Context(), id, in)
	}
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.logForm(w, r, c, cur, in, conFriendly(err))
		return
	}
	redirect(w, "/site-logs/"+url.PathEscape(saved.ID)+"?notice="+saved.Status)
}

type revisionRow struct {
	Version int
	By, At  string
	Weather string
	Text    coreclient.SiteLogText
}

type logView struct {
	Log       coreclient.SiteLog
	Site      string
	Author    string
	Weather   string
	Mine      bool
	Revisions []revisionRow
}

func (h *liveHandler) logPage(w http.ResponseWriter, r *http.Request, c constructionAPI, id, notice, errMsg string) {
	_, me := h.state()
	ctx := r.Context()
	l, err := c.SiteLog(ctx, id)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	if l.AuthorID == me.UserID && l.Status == "draft" && r.URL.Query().Get("view") == "" {
		in := coreclient.SiteLogInput{Version: l.Version, SiteID: l.SiteID, Date: l.Date, Status: l.Status, Weather: l.Weather, Text: l.Text}
		h.logForm(w, r, c, &l, in, errMsg)
		return
	}
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "site-logs", err)
		return
	}
	v := logView{Log: l, Site: n.site(l.SiteID), Author: n.person(l.AuthorID), Weather: strings.Join(l.Weather, ", "), Mine: l.AuthorID == me.UserID}
	if l.Status == "saved" {
		revs, err := c.SiteLogRevisions(ctx, id)
		if err != nil {
			h.conFail(w, r, "site-logs", err)
			return
		}
		for _, rv := range revs {
			v.Revisions = append(v.Revisions, revisionRow{Version: rv.Version, By: n.person(rv.EditedBy), At: rv.EditedAt.In(h.loc).Format("2 Jan 2006 15:04"),
				Weather: strings.Join(rv.Weather, ", "), Text: rv.Text})
		}
	}
	h.render(w, r, "sitelog", pageView{Title: "Site log", Me: me, Nav: "site-logs", Notice: notice, Error: errMsg, Data: v})
}

// ---- Safety ----

type checkRow struct {
	ID, Date, Site, By, Incident string
	Talk                         bool
	Hazards, Present             int
	Report                       bool
}

type checksView struct {
	Sites []siteOption
	Site  string
	Rows  []checkRow
}

func (h *liveHandler) checksPage(w http.ResponseWriter, r *http.Request, c constructionAPI, notice string) {
	_, me := h.state()
	ctx := r.Context()
	site := conID(r.URL.Query().Get("site"))
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	checks, err := c.SafetyChecks(ctx, site)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	v := checksView{Sites: n.options(site, false), Site: site}
	for _, x := range checks {
		row := checkRow{ID: x.ID, Date: x.Date, Site: n.site(x.SiteID), By: n.person(x.ByID), Incident: conIncidentText[x.Incident],
			Talk: x.TalkHeld, Hazards: len(x.Hazards), Report: x.ReportNeeded}
		for _, hz := range x.Hazards {
			if hz.Status == "present" {
				row.Present++
			}
		}
		v.Rows = append(v.Rows, row)
	}
	h.render(w, r, "safety", pageView{Title: "Safety", Me: me, Nav: "safety", Notice: notice, Data: v})
}

type hazardFormRow struct {
	N        int
	Kind     string
	Severity string
	Action   string
}

type incidentOption struct {
	Value, Label string
	Selected     bool
}

type checkFormView struct {
	Sites      []siteOption
	In         coreclient.SafetyCheckInput
	Incidents  []incidentOption
	Hazards    []string
	Severities []string
	Rows       []hazardFormRow
	Today      string
}

func (h *liveHandler) checkForm(w http.ResponseWriter, r *http.Request, c constructionAPI, in coreclient.SafetyCheckInput, errMsg string) {
	_, me := h.state()
	ctx := r.Context()
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	lists, err := c.SiteLists(ctx)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	v := checkFormView{Sites: n.options(in.SiteID, true), In: in, Hazards: lists.Hazards, Severities: lists.Severities, Today: h.today()}
	for _, k := range lists.Incidents {
		label := conIncidentText[k]
		if label == "" {
			label = k
		}
		v.Incidents = append(v.Incidents, incidentOption{Value: k, Label: label, Selected: k == in.Incident})
	}
	for i := 0; i < conHazardRows; i++ {
		row := hazardFormRow{N: i}
		if i < len(in.Hazards) {
			row.Kind, row.Severity, row.Action = in.Hazards[i].Kind, in.Hazards[i].Severity, in.Hazards[i].Action
		}
		v.Rows = append(v.Rows, row)
	}
	h.render(w, r, "safetyform", pageView{Title: "New safety check", Me: me, Nav: "safety", Error: errMsg, Data: v})
}

func (h *liveHandler) checkFile(w http.ResponseWriter, r *http.Request, c constructionAPI) {
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	in := coreclient.SafetyCheckInput{SiteID: conID(f("site")), Date: f("date"), TalkHeld: r.FormValue("talk") == "yes",
		TalkTopic: f("talk_topic"), Incident: f("incident"), IncidentNote: f("incident_note"), Hazards: []coreclient.HazardInput{}}
	for i := 0; i < conHazardRows; i++ {
		k := strings.TrimSpace(r.FormValue("hazard_" + strconv.Itoa(i)))
		if k == "" {
			continue
		}
		in.Hazards = append(in.Hazards, coreclient.HazardInput{Kind: k, Severity: r.FormValue("severity_" + strconv.Itoa(i)),
			Action: strings.TrimSpace(r.FormValue("action_" + strconv.Itoa(i)))})
	}
	msg := ""
	switch {
	case in.SiteID == "":
		msg = "Pick the site."
	case conDate(in.Date) == "":
		msg = "Pick the day."
	case in.Incident == "":
		msg = "Say whether anything happened."
	case in.Incident != "none" && in.IncidentNote == "":
		msg = "Say briefly what happened."
	case tooLong(in.TalkTopic, conMaxShort) || tooLong(in.IncidentNote, conMaxLong):
		msg = "The topic is up to 500 characters, what happened up to 4000."
	}
	for _, hz := range in.Hazards {
		if msg == "" && (tooLong(hz.Kind, 80) || tooLong(hz.Action, conMaxShort)) {
			msg = "A hazard is up to 80 characters, its action up to 500."
		}
	}
	if msg != "" {
		h.checkForm(w, r, c, in, msg)
		return
	}
	x, err := c.FileSafetyCheck(r.Context(), in)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.checkForm(w, r, c, in, conFriendly(err))
		return
	}
	notice := "check"
	if x.ReportNeeded {
		notice = "report"
	}
	redirect(w, "/safety/"+url.PathEscape(x.ID)+"?notice="+notice)
}

type hazardRow struct {
	coreclient.SiteHazard
	By, Cleared string
}

type checkView struct {
	Check    coreclient.SafetyCheck
	Site     string
	By       string
	Incident string
	Hazards  []hazardRow
}

func (h *liveHandler) checkPage(w http.ResponseWriter, r *http.Request, c constructionAPI, id, notice, errMsg string) {
	_, me := h.state()
	ctx := r.Context()
	x, err := c.SafetyCheck(ctx, id)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "safety", err)
		return
	}
	v := checkView{Check: x, Site: n.site(x.SiteID), By: n.person(x.ByID), Incident: conIncidentText[x.Incident]}
	for _, hz := range x.Hazards {
		row := hazardRow{SiteHazard: hz, By: n.person(hz.ByID)}
		if hz.ClearedAt != nil {
			row.Cleared = n.person(hz.ClearedBy) + ", " + hz.ClearedAt.In(h.loc).Format("2 Jan 15:04")
		}
		v.Hazards = append(v.Hazards, row)
	}
	h.render(w, r, "safetycheck", pageView{Title: "Safety check", Me: me, Nav: "safety", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) hazardClear(w http.ResponseWriter, r *http.Request, c constructionAPI, id string) {
	if conID(id) == "" {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	back := r.FormValue("back")
	if back != "board" {
		back = conID(r.FormValue("check"))
	}
	if err := c.ClearHazard(r.Context(), id); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if back != "" && back != "board" {
			h.checkPage(w, r, c, back, "", conFriendly(err))
			return
		}
		h.boardPage(w, r, c, "", "", conFriendly(err))
		return
	}
	switch back {
	case "board", "":
		redirect(w, conBack("/board", siteQuery(r.FormValue("site")), "cleared"))
	default:
		redirect(w, "/safety/"+url.PathEscape(back)+"?notice=cleared")
	}
}

func siteQuery(site string) url.Values {
	q := url.Values{}
	if conID(site) != "" {
		q.Set("site", site)
	}
	return q
}

// ---- Crew board ----

type boardLogRow struct {
	ID, Date, Site, Author, Tomorrow, CrewNote string
}

type boardNoteRow struct {
	ID, Site, By, At, Text string
}

type boardHazardRow struct {
	ID, Site, Kind, Severity, Action, By, Since string
}

type boardView struct {
	Admin   bool
	Sites   []siteOption
	Site    string
	Logs    []boardLogRow
	Hazards []boardHazardRow
	Notes   []boardNoteRow
}

func (h *liveHandler) boardPage(w http.ResponseWriter, r *http.Request, c constructionAPI, site, notice, errMsg string) {
	_, me := h.state()
	ctx := r.Context()
	n, err := h.conNames(ctx, c)
	if err != nil {
		h.conFail(w, r, "board", err)
		return
	}
	b, err := c.CrewBoard(ctx, site)
	if err != nil {
		h.conFail(w, r, "board", err)
		return
	}
	v := boardView{Admin: conOffice(me), Sites: n.options(site, true), Site: site}
	for _, l := range b.Logs {
		v.Logs = append(v.Logs, boardLogRow{ID: l.LogID, Date: l.Date, Site: n.site(l.SiteID), Author: n.person(l.AuthorID),
			Tomorrow: l.Tomorrow, CrewNote: l.CrewNote})
	}
	for _, hz := range b.Hazards {
		v.Hazards = append(v.Hazards, boardHazardRow{ID: hz.ID, Site: n.site(hz.SiteID), Kind: hz.Kind, Severity: hz.Severity,
			Action: hz.Action, By: n.person(hz.ByID), Since: hz.CreatedAt.In(h.loc).Format("2 Jan")})
	}
	for _, x := range b.Notes {
		v.Notes = append(v.Notes, boardNoteRow{ID: x.ID, Site: n.site(x.SiteID), By: n.person(x.PostedBy),
			At: x.PostedAt.In(h.loc).Format("2 Jan 15:04"), Text: x.Text})
	}
	h.render(w, r, "board", pageView{Title: "Crew board", Me: me, Nav: "board", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) boardPost(w http.ResponseWriter, r *http.Request, c constructionAPI) {
	site := conID(r.FormValue("site"))
	text := strings.TrimSpace(r.FormValue("text"))
	switch {
	case site == "":
		h.boardPage(w, r, c, "", "", "Pick the site the note is for.")
		return
	case text == "" || tooLong(text, conMaxNote):
		h.boardPage(w, r, c, site, "", "A note is 1 to 1000 characters.")
		return
	}
	if err := c.PostBoardNote(r.Context(), site, text); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.boardPage(w, r, c, site, "", conFriendly(err))
		return
	}
	redirect(w, conBack("/board", siteQuery(r.FormValue("filter")), "posted"))
}

func (h *liveHandler) boardRemove(w http.ResponseWriter, r *http.Request, c constructionAPI, id string) {
	if conID(id) == "" {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if err := c.RemoveBoardNote(r.Context(), id); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.boardPage(w, r, c, "", "", conFriendly(err))
		return
	}
	redirect(w, conBack("/board", siteQuery(r.FormValue("filter")), "removed"))
}

// conOffice is whether me does the office's work, mirrored from the server
// only to show the office's forms: an admin, and in the construction build
// the front desk too.
func conOffice(me coreclient.Me) bool {
	return me.Role == "admin" || (me.Build == "construction" && me.Role == "front_desk")
}
