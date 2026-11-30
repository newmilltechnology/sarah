//go:build !assembly || m_construction

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The construction staff calls (/v1/construction/...). The server mounts
// them when it carries the construction module; when it does not, they
// answer 404. Site logs, checks and notes can name people: the window shows
// them and keeps them nowhere.

// SiteInfo is a job site's emergency information.
type SiteInfo struct {
	Address         string `json:"address"`
	GPS             string `json:"gps"`
	Hospital        string `json:"hospital"`
	HospitalAddress string `json:"hospital_address"`
	HospitalPhone   string `json:"hospital_phone"`
	Cell            string `json:"cell_coverage"`
	Notes           string `json:"notes"`
}

// SiteLead is a staff member's position on a site.
type SiteLead struct {
	UserID   string `json:"user_id"`
	Position string `json:"position"`
}

// JobSite is a job site.
type JobSite struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	CustomerID string     `json:"customer_id,omitempty"`
	Info       SiteInfo   `json:"info"`
	Leads      []SiteLead `json:"leads"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// SiteInput is what creating or changing a site sends.
type SiteInput struct {
	Name       string   `json:"name"`
	Status     string   `json:"status,omitempty"`
	CustomerID string   `json:"customer_id,omitempty"`
	Info       SiteInfo `json:"info"`
}

// SiteLogText is a site log's text.
type SiteLogText struct {
	OnSite    string   `json:"on_site"`
	Work      string   `json:"work"`
	Materials string   `json:"materials"`
	Visitors  string   `json:"visitors"`
	Delays    string   `json:"delays"`
	Tools     []string `json:"tools"`
	Tomorrow  string   `json:"tomorrow"`
	CrewNote  string   `json:"crew_note"`
}

// SiteLog is one person's end-of-day report for a site and day.
type SiteLog struct {
	ID        string      `json:"id"`
	SiteID    string      `json:"site_id"`
	Date      string      `json:"date"`
	AuthorID  string      `json:"author_id"`
	Status    string      `json:"status"`
	Weather   []string    `json:"weather"`
	Text      SiteLogText `json:"text"`
	Version   int         `json:"version"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// SiteLogInput is what saving a log sends.
type SiteLogInput struct {
	Version int         `json:"version,omitempty"`
	SiteID  string      `json:"site_id"`
	Date    string      `json:"date"`
	Status  string      `json:"status"`
	Weather []string    `json:"weather"`
	Text    SiteLogText `json:"text"`
}

// SiteLogRevision is a saved log's text before an edit.
type SiteLogRevision struct {
	Version  int         `json:"version"`
	Weather  []string    `json:"weather"`
	Text     SiteLogText `json:"text"`
	EditedBy string      `json:"edited_by"`
	EditedAt time.Time   `json:"edited_at"`
}

// SiteHazard is a hazard a safety check found.
type SiteHazard struct {
	ID        string     `json:"id"`
	CheckID   string     `json:"check_id"`
	SiteID    string     `json:"site_id"`
	Kind      string     `json:"kind"`
	Custom    bool       `json:"custom"`
	Severity  string     `json:"severity"`
	Action    string     `json:"action"`
	Status    string     `json:"status"`
	ByID      string     `json:"by_id"`
	CreatedAt time.Time  `json:"created_at"`
	ClearedBy string     `json:"cleared_by,omitempty"`
	ClearedAt *time.Time `json:"cleared_at,omitempty"`
}

// SafetyCheck is a daily safety check.
type SafetyCheck struct {
	ID       string `json:"id"`
	SiteID   string `json:"site_id"`
	Date     string `json:"date"`
	ByID     string `json:"by_id"`
	TalkHeld bool   `json:"talk_held"`
	Incident string `json:"incident"`
	Text     struct {
		TalkTopic    string `json:"talk_topic"`
		IncidentNote string `json:"incident_note"`
	} `json:"text"`
	Hazards      []SiteHazard `json:"hazards"`
	CreatedAt    time.Time    `json:"created_at"`
	ReportNeeded bool         `json:"report_needed"`
}

// HazardInput is one hazard on a new check.
type HazardInput struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Action   string `json:"action"`
}

// SafetyCheckInput is what filing a check sends.
type SafetyCheckInput struct {
	SiteID       string        `json:"site_id"`
	Date         string        `json:"date"`
	TalkHeld     bool          `json:"talk_held"`
	TalkTopic    string        `json:"talk_topic"`
	Incident     string        `json:"incident"`
	IncidentNote string        `json:"incident_note"`
	Hazards      []HazardInput `json:"hazards"`
}

// BoardNote is a note posted on the crew board.
type BoardNote struct {
	ID       string    `json:"id"`
	SiteID   string    `json:"site_id"`
	Text     string    `json:"text"`
	PostedBy string    `json:"posted_by"`
	PostedAt time.Time `json:"posted_at"`
}

// CrewBoard is the crew board.
type CrewBoard struct {
	Logs []struct {
		LogID    string `json:"log_id"`
		SiteID   string `json:"site_id"`
		Date     string `json:"date"`
		AuthorID string `json:"author_id"`
		Tomorrow string `json:"tomorrow"`
		CrewNote string `json:"crew_note"`
	} `json:"logs"`
	Hazards []SiteHazard `json:"hazards"`
	Notes   []BoardNote  `json:"notes"`
}

// SiteLists is the tap lists the pages offer.
type SiteLists struct {
	Weather    []string `json:"weather"`
	Hazards    []string `json:"hazards"`
	Incidents  []string `json:"incidents"`
	Severities []string `json:"severities"`
}

const conBase = "/v1/construction"

func withQuery(route string, q url.Values) string {
	if len(q) == 0 {
		return route
	}
	return route + "?" + q.Encode()
}

// SiteLists reads the tap lists.
func (c *Client) SiteLists(ctx context.Context) (SiteLists, error) {
	var out struct {
		Lists SiteLists `json:"lists"`
	}
	return out.Lists, c.call(ctx, http.MethodGet, conBase+"/lists", nil, nil, &out)
}

// JobSites lists every site.
func (c *Client) JobSites(ctx context.Context) ([]JobSite, error) {
	var out struct {
		Sites []JobSite `json:"sites"`
	}
	return out.Sites, c.call(ctx, http.MethodGet, conBase+"/sites", nil, nil, &out)
}

// JobSite reads one site.
func (c *Client) JobSite(ctx context.Context, id string) (JobSite, error) {
	var out struct {
		Site JobSite `json:"site"`
	}
	return out.Site, c.call(ctx, http.MethodGet, conBase+"/sites/"+url.PathEscape(id), nil, nil, &out)
}

// CreateJobSite adds a site.
func (c *Client) CreateJobSite(ctx context.Context, in SiteInput) (JobSite, error) {
	var out struct {
		Site JobSite `json:"site"`
	}
	return out.Site, c.call(ctx, http.MethodPost, conBase+"/sites", in, nil, &out)
}

// UpdateJobSite changes a site.
func (c *Client) UpdateJobSite(ctx context.Context, id string, in SiteInput) (JobSite, error) {
	var out struct {
		Site JobSite `json:"site"`
	}
	return out.Site, c.call(ctx, http.MethodPut, conBase+"/sites/"+url.PathEscape(id), in, nil, &out)
}

// SetSiteLeads replaces a site's supervisors and safety representatives.
func (c *Client) SetSiteLeads(ctx context.Context, id string, leads []SiteLead) (JobSite, error) {
	var out struct {
		Site JobSite `json:"site"`
	}
	if leads == nil {
		leads = []SiteLead{}
	}
	return out.Site, c.call(ctx, http.MethodPut, conBase+"/sites/"+url.PathEscape(id)+"/leads", map[string]any{"leads": leads}, nil, &out)
}

// SiteLogs lists logs; empty filters match all.
func (c *Client) SiteLogs(ctx context.Context, siteID, from, to string, limit int) ([]SiteLog, error) {
	q := url.Values{}
	for k, v := range map[string]string{"site": siteID, "from": from, "to": to} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out struct {
		Logs []SiteLog `json:"logs"`
	}
	return out.Logs, c.call(ctx, http.MethodGet, withQuery(conBase+"/logs", q), nil, nil, &out)
}

// SiteLog reads one log.
func (c *Client) SiteLog(ctx context.Context, id string) (SiteLog, error) {
	var out struct {
		Log SiteLog `json:"log"`
	}
	return out.Log, c.call(ctx, http.MethodGet, conBase+"/logs/"+url.PathEscape(id), nil, nil, &out)
}

// CreateSiteLog files the caller's log.
func (c *Client) CreateSiteLog(ctx context.Context, in SiteLogInput) (SiteLog, error) {
	in.Version = 0
	var out struct {
		Log SiteLog `json:"log"`
	}
	return out.Log, c.call(ctx, http.MethodPost, conBase+"/logs", in, nil, &out)
}

// UpdateSiteLog changes the caller's log; in.Version is the version read.
func (c *Client) UpdateSiteLog(ctx context.Context, id string, in SiteLogInput) (SiteLog, error) {
	var out struct {
		Log SiteLog `json:"log"`
	}
	return out.Log, c.call(ctx, http.MethodPut, conBase+"/logs/"+url.PathEscape(id), in, nil, &out)
}

// SiteLogRevisions reads a log's earlier versions.
func (c *Client) SiteLogRevisions(ctx context.Context, id string) ([]SiteLogRevision, error) {
	var out struct {
		Revisions []SiteLogRevision `json:"revisions"`
	}
	return out.Revisions, c.call(ctx, http.MethodGet, conBase+"/logs/"+url.PathEscape(id)+"/revisions", nil, nil, &out)
}

// SafetyChecks lists checks, newest first.
func (c *Client) SafetyChecks(ctx context.Context, siteID string) ([]SafetyCheck, error) {
	q := url.Values{}
	if siteID != "" {
		q.Set("site", siteID)
	}
	var out struct {
		Checks []SafetyCheck `json:"checks"`
	}
	return out.Checks, c.call(ctx, http.MethodGet, withQuery(conBase+"/checks", q), nil, nil, &out)
}

// SafetyCheck reads one check with its hazards.
func (c *Client) SafetyCheck(ctx context.Context, id string) (SafetyCheck, error) {
	var out struct {
		Check SafetyCheck `json:"check"`
	}
	return out.Check, c.call(ctx, http.MethodGet, conBase+"/checks/"+url.PathEscape(id), nil, nil, &out)
}

// FileSafetyCheck files a check.
func (c *Client) FileSafetyCheck(ctx context.Context, in SafetyCheckInput) (SafetyCheck, error) {
	if in.Hazards == nil {
		in.Hazards = []HazardInput{}
	}
	var out struct {
		Check SafetyCheck `json:"check"`
	}
	return out.Check, c.call(ctx, http.MethodPost, conBase+"/checks", in, nil, &out)
}

// ClearHazard marks a hazard gone.
func (c *Client) ClearHazard(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, conBase+"/hazards/"+url.PathEscape(id)+"/clear", nil, nil, nil)
}

// PostBoardNote posts a note; siteID "" is every site.
func (c *Client) PostBoardNote(ctx context.Context, siteID, text string) error {
	return c.call(ctx, http.MethodPost, conBase+"/notes", map[string]string{"site_id": siteID, "text": text}, nil, nil)
}

// RemoveBoardNote takes a note off the board.
func (c *Client) RemoveBoardNote(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, conBase+"/notes/"+url.PathEscape(id)+"/remove", nil, nil, nil)
}

// CrewBoard reads the board for one site, or every site when siteID is "".
func (c *Client) CrewBoard(ctx context.Context, siteID string) (CrewBoard, error) {
	q := url.Values{}
	if siteID != "" {
		q.Set("site", siteID)
	}
	var out struct {
		Board CrewBoard `json:"board"`
	}
	return out.Board, c.call(ctx, http.MethodGet, withQuery(conBase+"/board", q), nil, nil, &out)
}
