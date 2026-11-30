// Package construction is the construction industry layer (plan v2, design
// v1 approved by Nicky 2026-11-30): job sites with their emergency
// information, daily site logs, daily safety checks with their hazards, and
// a crew board per site.
//
// Words: a "job site" is a place the company works; a "site log" is the
// end-of-day report one person writes for one site; a "safety check" is the
// morning safety talk and hazard check; the "crew board" shows each site's
// plan for tomorrow, its crew notes, its hazards still present, and notes an
// office posts.
//
// Free text can name people and injuries, so every free-text field is
// stored sealed with the field key (internal/fieldcrypt), bound by its aad
// to its tenant and record. Logs, audit rows and errors carry ids only.
// Photos, incident reports, sign-offs and checklists live in the documents
// and forms base modules; this module registers its owners there.
package construction

import (
	"time"

	"newmill-platform/internal/phiguard"
)

// The module's name and the key of the service it provides.
const (
	ModuleName  = "construction"
	ServiceName = "construction" // *Service
)

// CodeConflict is a request that is well formed but clashes with a record
// already there: a second log for the same site, day and author, a site
// name in use, a stale version, or a hazard already cleared. HTTP answers
// 409.
const CodeConflict phiguard.Code = "conflict"

var (
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict  error = &phiguard.ClientError{Code: CodeConflict}
)

// Site statuses.
const (
	SiteActive = "active"
	SiteClosed = "closed"
)

// Positions a staff member can hold on a site. The office (an
// administrator) gives them; they widen nothing but who may clear a hazard.
const (
	PositionSupervisor = "supervisor"
	PositionSafetyRep  = "safety_rep"
)

// Site log statuses. A draft is seen by its author only.
const (
	LogDraft = "draft"
	LogSaved = "saved"
)

// Incident kinds a safety check records. Anything but none asks for an
// incident report from each person involved, the same day.
const (
	IncidentNone      = "none"
	IncidentCloseCall = "close_call"
	IncidentFirstAid  = "first_aid"
	IncidentInjury    = "injury"
	IncidentDamage    = "damage"
)

// Hazard severities and statuses.
const (
	SeverityLow    = "low"
	SeverityMedium = "medium"
	SeverityHigh   = "high"

	HazardPresent = "present"
	HazardCleared = "cleared"
)

// Weather is the tap list a site log offers.
var Weather = []string{"Sunny", "Cloudy", "Rain", "Snow", "Windy", "Fog", "Freezing rain"}

// Hazards is the tap list a safety check offers. A custom hazard may be
// added beside them.
var Hazards = []string{"Working at heights", "Ladders or scaffolding", "Open excavation", "Overhead power lines",
	"Ice or slippery ground", "Extreme cold", "Extreme heat", "Inclement weather", "Heavy equipment", "Power tools",
	"Dust or silica", "Trip hazards or mess", "Heavy lifting", "Public or homeowner nearby"}

// Incidents and Severities are the allowed values, in the order offered.
var (
	Incidents  = []string{IncidentNone, IncidentCloseCall, IncidentFirstAid, IncidentInjury, IncidentDamage}
	Severities = []string{SeverityLow, SeverityMedium, SeverityHigh}
)

// Limits.
const (
	MaxName      = 120  // a site's name
	MaxHazard    = 80   // a custom hazard's name
	MaxShort     = 500  // a one-line field
	MaxLong      = 4000 // a paragraph field
	MaxTools     = 30   // tool repair items on one log
	MaxHazards   = 30   // hazards on one check
	MaxNote      = 1000 // a board note
	MaxPeople    = 50   // leads on a site
	MaxListLimit = 500  // rows a list returns
	BoardDays    = 14   // how far back the board looks for a site's latest logs
)

// SiteInfo is a site's emergency information. Sealed.
type SiteInfo struct {
	Address         string `json:"address"`
	GPS             string `json:"gps"`
	Hospital        string `json:"hospital"`
	HospitalAddress string `json:"hospital_address"`
	HospitalPhone   string `json:"hospital_phone"`
	Cell            string `json:"cell_coverage"`
	Notes           string `json:"notes"`
}

// Lead is a staff member's position on a site.
type Lead struct {
	UserID   string `json:"user_id"`
	Position string `json:"position"`
}

// Site is a job site.
type Site struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"-"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	CustomerID string    `json:"customer_id,omitempty"`
	Info       SiteInfo  `json:"info"`
	Leads      []Lead    `json:"leads"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// LogText is a site log's free text. Sealed.
type LogText struct {
	OnSite    string   `json:"on_site"`
	Work      string   `json:"work"`
	Materials string   `json:"materials"`
	Visitors  string   `json:"visitors"`
	Delays    string   `json:"delays"`
	Tools     []string `json:"tools"`
	Tomorrow  string   `json:"tomorrow"`
	CrewNote  string   `json:"crew_note"`
}

// Log is one person's end-of-day report for one site and day.
type Log struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"-"`
	SiteID    string    `json:"site_id"`
	Date      string    `json:"date"` // YYYY-MM-DD in the business time zone
	AuthorID  string    `json:"author_id"`
	Status    string    `json:"status"`
	Weather   []string  `json:"weather"`
	Text      LogText   `json:"text"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Revision is a saved log's text as it stood before an edit.
type Revision struct {
	LogID    string    `json:"log_id"`
	Version  int       `json:"version"`
	Weather  []string  `json:"weather"`
	Text     LogText   `json:"text"`
	EditedBy string    `json:"edited_by"`
	EditedAt time.Time `json:"edited_at"`
}

// CheckText is a safety check's free text. Sealed.
type CheckText struct {
	TalkTopic    string `json:"talk_topic"`
	IncidentNote string `json:"incident_note"`
}

// Check is a daily safety check, or a hazard report anyone files.
type Check struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"-"`
	SiteID    string    `json:"site_id"`
	Date      string    `json:"date"`
	ByID      string    `json:"by_id"`
	TalkHeld  bool      `json:"talk_held"`
	Incident  string    `json:"incident"`
	Text      CheckText `json:"text"`
	Hazards   []Hazard  `json:"hazards"`
	CreatedAt time.Time `json:"created_at"`
	// ReportNeeded is true when Incident is not none: each person involved
	// files an incident report the same day.
	ReportNeeded bool `json:"report_needed"`
}

// Hazard is one hazard a check found. It stays on the board until cleared.
type Hazard struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"-"`
	CheckID   string     `json:"check_id"`
	SiteID    string     `json:"site_id"`
	Kind      string     `json:"kind"`
	Custom    bool       `json:"custom"`
	Severity  string     `json:"severity"`
	Action    string     `json:"action"` // sealed
	Status    string     `json:"status"`
	ByID      string     `json:"by_id"`
	CreatedAt time.Time  `json:"created_at"`
	ClearedBy string     `json:"cleared_by,omitempty"`
	ClearedAt *time.Time `json:"cleared_at,omitempty"`
}

// Note is a note posted on the crew board. SiteID "" is every site.
type Note struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"-"`
	SiteID    string     `json:"site_id"`
	Text      string     `json:"text"` // sealed
	PostedBy  string     `json:"posted_by"`
	PostedAt  time.Time  `json:"posted_at"`
	RemovedBy string     `json:"removed_by,omitempty"`
	RemovedAt *time.Time `json:"removed_at,omitempty"`
}

// BoardLog is what a saved site log shows on the board.
type BoardLog struct {
	LogID    string `json:"log_id"`
	SiteID   string `json:"site_id"`
	Date     string `json:"date"`
	AuthorID string `json:"author_id"`
	Tomorrow string `json:"tomorrow"`
	CrewNote string `json:"crew_note"`
}

// Board is the crew board for one site or every site.
type Board struct {
	Logs    []BoardLog `json:"logs"`
	Hazards []Hazard   `json:"hazards"`
	Notes   []Note     `json:"notes"`
}

// Lists is the tap lists the pages offer.
type Lists struct {
	Weather    []string `json:"weather"`
	Hazards    []string `json:"hazards"`
	Incidents  []string `json:"incidents"`
	Severities []string `json:"severities"`
}

// TapLists returns copies of the tap lists.
func TapLists() Lists {
	cp := func(s []string) []string { return append([]string(nil), s...) }
	return Lists{Weather: cp(Weather), Hazards: cp(Hazards), Incidents: cp(Incidents), Severities: cp(Severities)}
}
