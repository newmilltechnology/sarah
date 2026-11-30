//go:build !assembly || m_construction

package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeSite   = "7a7a7a7a-0000-4000-8000-0000000005a1"
	fakeSite2  = "7a7a7a7a-0000-4000-8000-0000000005a2"
	fakeLog    = "7a7a7a7a-0000-4000-8000-00000000010b"
	fakeCheck  = "7a7a7a7a-0000-4000-8000-00000000c0c1"
	fakeHazard = "7a7a7a7a-0000-4000-8000-0000000000ab"
	fakeNote   = "7a7a7a7a-0000-4000-8000-0000000000ee"
)

// constructionFake is the window's fake server with the construction
// routes on.
type constructionFake struct {
	*fakeAPI
	off       bool
	logStatus string
	logAuthor string
	actionErr error
	lastLog   coreclient.SiteLogInput
	lastCheck coreclient.SafetyCheckInput
}

func (c *constructionFake) offErr() error {
	return &coreclient.APIError{Status: 404, Code: "not_found"}
}

func (c *constructionFake) SiteLists(ctx context.Context) (coreclient.SiteLists, error) {
	return coreclient.SiteLists{Weather: []string{"Sunny", "Rain"}, Hazards: []string{"Open trench", "Ice"},
		Incidents: []string{"none", "close_call", "injury"}, Severities: []string{"low", "medium", "high"}}, nil
}
func (c *constructionFake) site(id string) coreclient.JobSite {
	s := coreclient.JobSite{ID: id, Name: "SYNTH <Ridge> lot", Status: "active",
		Info:  coreclient.SiteInfo{Address: "SYNTH 1 Test Road", Hospital: "SYNTH General"},
		Leads: []coreclient.SiteLead{{UserID: fakeClinician, Position: "supervisor"}}}
	if id == fakeSite2 {
		s.Name, s.Status, s.Leads = "SYNTH Old yard", "closed", nil
	}
	return s
}
func (c *constructionFake) JobSites(ctx context.Context) ([]coreclient.JobSite, error) {
	if c.off {
		return nil, c.offErr()
	}
	return []coreclient.JobSite{c.site(fakeSite), c.site(fakeSite2)}, nil
}
func (c *constructionFake) JobSite(ctx context.Context, id string) (coreclient.JobSite, error) {
	if id != fakeSite && id != fakeSite2 {
		return coreclient.JobSite{}, c.offErr()
	}
	return c.site(id), nil
}
func (c *constructionFake) CreateJobSite(ctx context.Context, in coreclient.SiteInput) (coreclient.JobSite, error) {
	c.log("create:" + in.Name + ":" + in.Info.Hospital)
	return c.site(fakeSite), nil
}
func (c *constructionFake) UpdateJobSite(ctx context.Context, id string, in coreclient.SiteInput) (coreclient.JobSite, error) {
	c.log("update:" + id + ":" + in.Name + ":" + in.Status)
	return c.site(id), nil
}
func (c *constructionFake) SetSiteLeads(ctx context.Context, id string, leads []coreclient.SiteLead) (coreclient.JobSite, error) {
	s := "leads:" + id
	for _, l := range leads {
		s += ":" + l.UserID + "=" + l.Position
	}
	c.log(s)
	return c.site(id), nil
}
func (c *constructionFake) log1() coreclient.SiteLog {
	return coreclient.SiteLog{ID: fakeLog, SiteID: fakeSite, Date: "2026-11-23", AuthorID: c.logAuthor, Status: c.logStatus,
		Weather: []string{"Rain"}, Version: 3, Text: coreclient.SiteLogText{Work: "SYNTH <framed> walls", Tools: []string{"SYNTH saw"}, Tomorrow: "SYNTH roof"}}
}
func (c *constructionFake) SiteLogs(ctx context.Context, site, from, to string, limit int) ([]coreclient.SiteLog, error) {
	c.log("logs:" + site + ":" + from + ":" + to + ":" + strconv.Itoa(limit))
	return []coreclient.SiteLog{c.log1()}, nil
}
func (c *constructionFake) SiteLog(ctx context.Context, id string) (coreclient.SiteLog, error) {
	return c.log1(), nil
}
func (c *constructionFake) CreateSiteLog(ctx context.Context, in coreclient.SiteLogInput) (coreclient.SiteLog, error) {
	if c.actionErr != nil {
		return coreclient.SiteLog{}, c.actionErr
	}
	c.lastLog = in
	l := c.log1()
	l.Status = in.Status
	return l, nil
}
func (c *constructionFake) UpdateSiteLog(ctx context.Context, id string, in coreclient.SiteLogInput) (coreclient.SiteLog, error) {
	if c.actionErr != nil {
		return coreclient.SiteLog{}, c.actionErr
	}
	c.lastLog = in
	l := c.log1()
	l.Status = in.Status
	return l, nil
}
func (c *constructionFake) SiteLogRevisions(ctx context.Context, id string) ([]coreclient.SiteLogRevision, error) {
	return []coreclient.SiteLogRevision{{Version: 2, EditedBy: fakeClinician, EditedAt: time.Date(2026, 11, 23, 17, 0, 0, 0, time.UTC),
		Text: coreclient.SiteLogText{Work: "SYNTH first draft"}}}, nil
}
func (c *constructionFake) check() coreclient.SafetyCheck {
	x := coreclient.SafetyCheck{ID: fakeCheck, SiteID: fakeSite, Date: "2026-11-23", ByID: fakeAdmin, TalkHeld: true, Incident: "close_call", ReportNeeded: true,
		Hazards: []coreclient.SiteHazard{{ID: fakeHazard, Kind: "Open trench", Severity: "high", Action: "SYNTH taped off", Status: "present", ByID: fakeAdmin}}}
	x.Text.TalkTopic = "SYNTH ladders"
	return x
}
func (c *constructionFake) SafetyChecks(ctx context.Context, site string) ([]coreclient.SafetyCheck, error) {
	return []coreclient.SafetyCheck{c.check()}, nil
}
func (c *constructionFake) SafetyCheck(ctx context.Context, id string) (coreclient.SafetyCheck, error) {
	return c.check(), nil
}
func (c *constructionFake) FileSafetyCheck(ctx context.Context, in coreclient.SafetyCheckInput) (coreclient.SafetyCheck, error) {
	c.lastCheck = in
	x := c.check()
	x.ReportNeeded = in.Incident != "none"
	return x, nil
}
func (c *constructionFake) ClearHazard(ctx context.Context, id string) error {
	c.log("clear:" + id)
	return nil
}
func (c *constructionFake) PostBoardNote(ctx context.Context, site, text string) error {
	c.log("note:" + site + ":" + text)
	return nil
}
func (c *constructionFake) RemoveBoardNote(ctx context.Context, id string) error {
	c.log("remove:" + id)
	return nil
}
func (c *constructionFake) CrewBoard(ctx context.Context, site string) (coreclient.CrewBoard, error) {
	c.log("board:" + site)
	b := coreclient.CrewBoard{Hazards: c.check().Hazards,
		Notes: []coreclient.BoardNote{{ID: fakeNote, SiteID: fakeSite, Text: "SYNTH <b>gate</b> code changed", PostedBy: fakeAdmin, PostedAt: time.Date(2026, 11, 23, 7, 0, 0, 0, time.UTC)}}}
	b.Logs = append(b.Logs, struct {
		LogID    string `json:"log_id"`
		SiteID   string `json:"site_id"`
		Date     string `json:"date"`
		AuthorID string `json:"author_id"`
		Tomorrow string `json:"tomorrow"`
		CrewNote string `json:"crew_note"`
	}{LogID: fakeLog, SiteID: fakeSite, Date: "2026-11-23", AuthorID: fakeClinician, Tomorrow: "SYNTH roof"})
	return b, nil
}

func (c *constructionFake) called(s string) bool {
	for _, x := range c.calls {
		if x == s {
			return true
		}
	}
	return false
}

func signedInConstruction(t *testing.T, role string) (*liveHandler, *constructionFake) {
	t.Helper()
	c := &constructionFake{fakeAPI: &fakeAPI{role: role}, logStatus: "saved", logAuthor: fakeClinician}
	h := newLiveHandler(c, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, c
}

func TestConstructionOff(t *testing.T) {
	h, c := signedInConstruction(t, "admin")
	c.off = true
	for _, p := range []string{"/sites", "/site-logs", "/safety", "/board"} {
		if body := send(h, http.MethodGet, p, nil).Body.String(); !strings.Contains(body, "Construction is off") {
			t.Errorf("%s not off", p)
		}
	}
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/sites", nil).Body.String(); !strings.Contains(body, "Construction is off") {
		t.Fatal("no-construction API not shown as off")
	}
	if crewRole(coreclient.Me{Role: "vendor"}) || !crewRole(coreclient.Me{Role: "maintenance_tech"}) {
		t.Fatal("crew roles")
	}
}

func TestConstructionSites(t *testing.T) {
	h, c := signedInConstruction(t, "admin")
	body := send(h, http.MethodGet, "/sites", nil).Body.String()
	if !strings.Contains(body, "SYNTH &lt;Ridge&gt; lot") || !strings.Contains(body, "Closed sites (1)") || !strings.Contains(body, `name="hospital"`) ||
		!strings.Contains(body, `href="/sites">Sites</a>`) || !strings.Contains(body, `href="/board">Crew board</a>`) {
		t.Fatalf("sites = %s", body)
	}
	rec := send(h, http.MethodPost, "/sites", url.Values{"name": {" SYNTH New "}, "hospital": {"SYNTH Clinic"}})
	if rec.Header().Get("Location") != "/sites/"+fakeSite+"?notice=site" || !c.called("create:SYNTH New:SYNTH Clinic") {
		t.Fatalf("create = %q %v", rec.Header().Get("Location"), c.calls)
	}
	if body := send(h, http.MethodPost, "/sites", url.Values{"name": {""}}).Body.String(); !strings.Contains(body, "Give the site a name") {
		t.Fatal("empty name allowed")
	}
	body = send(h, http.MethodGet, "/sites/"+fakeSite, nil).Body.String()
	if !strings.Contains(body, "SYNTH General") || !strings.Contains(body, "SYNTH Clinician, Supervisor") || !strings.Contains(body, "Save positions") {
		t.Fatalf("site = %s", body)
	}
	rec = send(h, http.MethodPost, "/sites/"+fakeSite+"/leads", url.Values{"user": {fakeAdmin, fakeClinician}, "pos_" + fakeAdmin: {"safety_rep"}, "pos_" + fakeClinician: {""}})
	if !c.called("leads:"+fakeSite+":"+fakeAdmin+"=safety_rep") || rec.Header().Get("Location") != "/sites/"+fakeSite+"?notice=leads" {
		t.Fatalf("leads %v", c.calls)
	}
	if rec := send(h, http.MethodPost, "/sites/"+fakeSite+"/leads", url.Values{"user": {fakeAdmin}, "pos_" + fakeAdmin: {"boss"}}); rec.Code != 400 {
		t.Fatal("unknown position sent")
	}
	send(h, http.MethodPost, "/sites/"+fakeSite, url.Values{"name": {"SYNTH Ridge"}, "status": {"closed"}})
	if !c.called("update:" + fakeSite + ":SYNTH Ridge:closed") {
		t.Fatalf("update %v", c.calls)
	}
	// Crew add a site by name only and do not see the office forms.
	hc, _ := signedInConstruction(t, "maintenance_tech")
	body = send(hc, http.MethodGet, "/sites", nil).Body.String()
	if strings.Contains(body, `name="hospital"`) || !strings.Contains(body, "The office fills in") {
		t.Fatal("crew see the office's site form")
	}
	if body := send(hc, http.MethodGet, "/sites/"+fakeSite, nil).Body.String(); strings.Contains(body, "Save positions") || strings.Contains(body, "Save site") {
		t.Fatal("crew see the office's forms")
	}
}

func TestConstructionLogs(t *testing.T) {
	h, c := signedInConstruction(t, "clinician") // fakeAPI signs clinicians in as fakeClinician
	body := send(h, http.MethodGet, "/site-logs?site="+fakeSite+"&from=bad", nil).Body.String()
	if !c.called("logs:"+fakeSite+":::200") || !strings.Contains(body, "SYNTH Clinician") {
		t.Fatalf("logs = %v %s", c.calls, body)
	}
	body = send(h, http.MethodGet, "/site-logs/new?site="+fakeSite, nil).Body.String()
	if !strings.Contains(body, `value="`+fakeSite+`" selected`) || strings.Contains(body, fakeSite2) || !strings.Contains(body, "Keep as draft") {
		t.Fatalf("new log form = %s", body)
	}
	rec := send(h, http.MethodPost, "/site-logs", url.Values{"site": {fakeSite}, "date": {"2026-11-23"}, "weather": {"Rain", "Sunny"},
		"work": {" SYNTH work "}, "tools": {"SYNTH saw\r\n\r\n SYNTH drill "}, "save": {"draft"}})
	if rec.Header().Get("Location") != "/site-logs/"+fakeLog+"?notice=draft" || c.lastLog.Status != "draft" || len(c.lastLog.Text.Tools) != 2 ||
		c.lastLog.Text.Work != "SYNTH work" || len(c.lastLog.Weather) != 2 {
		t.Fatalf("create log %q %+v", rec.Header().Get("Location"), c.lastLog)
	}
	if body := send(h, http.MethodPost, "/site-logs", url.Values{"date": {"2026-11-23"}}).Body.String(); !strings.Contains(body, "Pick the site") {
		t.Fatal("log without site sent")
	}
	// A saved log: read view with history and a change form for its author.
	body = send(h, http.MethodGet, "/site-logs/"+fakeLog, nil).Body.String()
	if !strings.Contains(body, "SYNTH &lt;framed&gt; walls") || !strings.Contains(body, "Version 2, changed by SYNTH Clinician") ||
		!strings.Contains(body, "Save change") || strings.Contains(body, "Keep as draft") {
		t.Fatalf("log = %s", body)
	}
	rec = send(h, http.MethodPost, "/site-logs/"+fakeLog, url.Values{"version": {"3"}, "work": {"SYNTH more"}, "save": {"saved"}})
	if rec.Header().Get("Location") != "/site-logs/"+fakeLog+"?notice=saved" || c.lastLog.Version != 3 || c.lastLog.SiteID != fakeSite {
		t.Fatalf("update log %q %+v", rec.Header().Get("Location"), c.lastLog)
	}
	if body := send(h, http.MethodPost, "/site-logs/"+fakeLog, url.Values{"version": {"2"}, "save": {"saved"}}).Body.String(); !strings.Contains(body, "changed this since") {
		t.Fatal("stale version not caught")
	}
	// The author's draft opens as the form.
	c.logStatus = "draft"
	if body := send(h, http.MethodGet, "/site-logs/"+fakeLog, nil).Body.String(); !strings.Contains(body, "Keep as draft") {
		t.Fatal("draft not opened for editing")
	}
	// Someone else's saved log has no change form.
	c.logStatus, c.logAuthor = "saved", fakeAdmin
	if body := send(h, http.MethodGet, "/site-logs/"+fakeLog, nil).Body.String(); strings.Contains(body, "Save change") {
		t.Fatal("change form on someone else's log")
	}
}

func TestConstructionSafetyAndBoard(t *testing.T) {
	h, c := signedInConstruction(t, "admin")
	body := send(h, http.MethodGet, "/safety", nil).Body.String()
	if !strings.Contains(body, "1 still present") || !strings.Contains(body, "report due") || !strings.Contains(body, "Close call") {
		t.Fatalf("safety = %s", body)
	}
	if body := send(h, http.MethodGet, "/safety/new", nil).Body.String(); !strings.Contains(body, `<option value="Open trench">`) || !strings.Contains(body, "hazard_5") {
		t.Fatalf("safety form = %s", body)
	}
	form := url.Values{"site": {fakeSite}, "date": {"2026-11-23"}, "talk": {"yes"}, "incident": {"injury"}, "incident_note": {""},
		"hazard_0": {"Ice"}, "severity_0": {"high"}, "action_0": {"SYNTH salted"}, "hazard_3": {"SYNTH loose rail"}, "severity_3": {"low"}}
	if body := send(h, http.MethodPost, "/safety", form).Body.String(); !strings.Contains(body, "Say briefly what happened") || !strings.Contains(body, `value="SYNTH loose rail"`) {
		t.Fatal("incident without a note sent")
	}
	form.Set("incident_note", "SYNTH slipped")
	rec := send(h, http.MethodPost, "/safety", form)
	if rec.Header().Get("Location") != "/safety/"+fakeCheck+"?notice=report" || len(c.lastCheck.Hazards) != 2 || !c.lastCheck.TalkHeld {
		t.Fatalf("file %q %+v", rec.Header().Get("Location"), c.lastCheck)
	}
	body = send(h, http.MethodGet, "/safety/"+fakeCheck+"?notice=report", nil).Body.String()
	if !strings.Contains(body, "incident report today, in Forms") || !strings.Contains(body, "SYNTH ladders") || !strings.Contains(body, "Mark cleared") {
		t.Fatalf("check = %s", body)
	}
	rec = send(h, http.MethodPost, "/safety/hazards/"+fakeHazard+"/clear", url.Values{"check": {fakeCheck}})
	if rec.Header().Get("Location") != "/safety/"+fakeCheck+"?notice=cleared" || !c.called("clear:"+fakeHazard) {
		t.Fatalf("clear %q", rec.Header().Get("Location"))
	}
	rec = send(h, http.MethodPost, "/safety/hazards/"+fakeHazard+"/clear", url.Values{"back": {"board"}, "site": {fakeSite}})
	if rec.Header().Get("Location") != "/board?notice=cleared&site="+fakeSite {
		t.Fatalf("clear from board %q", rec.Header().Get("Location"))
	}

	body = send(h, http.MethodGet, "/board?site="+fakeSite, nil).Body.String()
	if !c.called("board:"+fakeSite) || !strings.Contains(body, "SYNTH &lt;b&gt;gate&lt;/b&gt;") || !strings.Contains(body, "Tomorrow:</b> SYNTH roof") ||
		!strings.Contains(body, "Take down") || !strings.Contains(body, "Open trench") {
		t.Fatalf("board = %s", body)
	}
	rec = send(h, http.MethodPost, "/board/notes", url.Values{"site": {fakeSite}, "text": {" SYNTH early start "}, "filter": {fakeSite}})
	if rec.Header().Get("Location") != "/board?notice=posted&site="+fakeSite || !c.called("note:"+fakeSite+":SYNTH early start") {
		t.Fatalf("post %q", rec.Header().Get("Location"))
	}
	if body := send(h, http.MethodPost, "/board/notes", url.Values{"site": {fakeSite}, "text": {strings.Repeat("a", 1001)}}).Body.String(); !strings.Contains(body, "1 to 1000") {
		t.Fatal("long note sent")
	}
	send(h, http.MethodPost, "/board/notes/"+fakeNote+"/remove", url.Values{})
	if !c.called("remove:" + fakeNote) {
		t.Fatal("remove not sent")
	}
	hc, _ := signedInConstruction(t, "front_desk")
	if body := send(hc, http.MethodGet, "/board", nil).Body.String(); strings.Contains(body, "Take down") {
		t.Fatal("crew can take notes down")
	}
}

func TestConstructionBodyLimit(t *testing.T) {
	h, c := signedInConstruction(t, "clinician")
	long := strings.Repeat("é", 3900)
	rec := send(h, http.MethodPost, "/site-logs", url.Values{"site": {fakeSite}, "date": {"2026-11-23"}, "work": {long}, "delays": {long}, "save": {"saved"}})
	if rec.Header().Get("Location") == "" || c.lastLog.Text.Work != long {
		t.Fatalf("long log refused: %d", rec.Code)
	}
}

func TestConOffice(t *testing.T) {
	for _, c := range []struct {
		role, build string
		want        bool
	}{{"admin", "clinic", true}, {"front_desk", "construction", true}, {"front_desk", "clinic", false}, {"maintenance_tech", "construction", false}} {
		if conOffice(coreclient.Me{Role: c.role, Build: c.build}) != c.want {
			t.Errorf("%s in %s", c.role, c.build)
		}
	}
}
