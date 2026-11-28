package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"newmill-platform/assets"
	"newmill-platform/client/coreclient"
)

// The live window: every page reads from and saves to the core server
// through coreclient, so what it shows is the clinic's real (synthetic)
// database. Sign-in is a password, then a security key or an
// authenticator-app code. Nothing here keeps clinic data between requests.

//go:embed ui/key.js
var keyJS []byte

//go:embed ui/session.js
var sessionJS []byte

// liveSecurityPolicy allows the one script the window serves itself, for
// the security-key ceremonies; nothing else runs.
const liveSecurityPolicy = "default-src 'none'; img-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'"

// liveAPI is what the window asks of the server. *coreclient.Client
// implements it; tests use a fake.
type liveAPI interface {
	Login(ctx context.Context, tenantID, email, password string) (bool, error)
	VerifyMFA(ctx context.Context, code string) error
	KeyMFABegin(ctx context.Context) (json.RawMessage, error)
	KeyMFAFinish(ctx context.Context, assertion json.RawMessage) error
	Me(ctx context.Context) (coreclient.Me, error)
	Logout(ctx context.Context) error

	Staff(ctx context.Context) ([]coreclient.Staff, error)
	Clients(ctx context.Context) ([]coreclient.ClientSummary, error)
	GetClient(ctx context.Context, id string) (coreclient.ClientRecord, error)
	CreateClient(ctx context.Context, rec coreclient.ClientRecord) (string, error)
	UpdateClient(ctx context.Context, rec coreclient.ClientRecord) error
	SetClientStatus(ctx context.Context, id, status string) error
	Notes(ctx context.Context, clientID string) ([]coreclient.Note, error)
	WriteNote(ctx context.Context, clientID, kind, amends, sessionDate, body string) (string, error)
	CareTeam(ctx context.Context, clientID string) ([]coreclient.Member, error)
	AddToCareTeam(ctx context.Context, clientID, clinicianID string) (string, error)
	EndCareTeam(ctx context.Context, memberID string) error
	PendingCareTeam(ctx context.Context) ([]coreclient.Member, error)
	ScheduleRange(ctx context.Context, clinicianID string, from, to time.Time) (coreclient.Schedule, error)
	Book(ctx context.Context, clinicianID, clientID, typeID string, start, end time.Time) (coreclient.Appointment, error)
	Move(ctx context.Context, id string, start, end time.Time) (coreclient.Appointment, error)
	Cancel(ctx context.Context, id string) (coreclient.Appointment, error)
	MarkAttendance(ctx context.Context, id string, attended bool) (coreclient.Appointment, error)
	AppointmentTypes(ctx context.Context) ([]coreclient.AppointmentType, error)
	KeyRegisterBegin(ctx context.Context) (json.RawMessage, error)
	KeyRegisterFinish(ctx context.Context, name string, credential json.RawMessage) (string, error)
	Keys(ctx context.Context) ([]coreclient.KeyInfo, error)
	RemoveKey(ctx context.Context, id string) error
	StartEnrollment(ctx context.Context, tenantID, email, setupCode string) (coreclient.EnrollStart, error)
	FinishEnrollment(ctx context.Context, ticket, code, password string) error
	StaffList(ctx context.Context) ([]coreclient.StaffMember, error)
	AddStaff(ctx context.Context, name, email, role string) (coreclient.SetupCode, error)
	StaffAction(ctx context.Context, id, action string) (*coreclient.SetupCode, error)
	SetSwitch(ctx context.Context, name, level string) error
	SwitchSettings(ctx context.Context) (coreclient.SwitchState, error)
	ModuleSettings(ctx context.Context) ([]coreclient.ModuleSetting, error)
	SetModuleSetting(ctx context.Context, key, value string) error
	Backup(ctx context.Context) (coreclient.BackupStatus, error)
	BackupNow(ctx context.Context) (coreclient.BackupStatus, error)
	SetBackupFolder(ctx context.Context, dir string) (coreclient.BackupStatus, error)
}

var _ liveAPI = (*coreclient.Client)(nil)

type livePhase int

const (
	liveSignedOut livePhase = iota
	liveSecondFactor
	liveSignedIn
)

// liveHandler serves the window. One mutex serializes every call to the
// server: coreclient is for one goroutine at a time.
type liveHandler struct {
	api    liveAPI
	theme  string // colour scheme: system, dark or light
	prefs  string // the window's preference file; "" keeps nothing
	clinic string // prefilled on the sign-in page; set by an installed copy
	tmpl   map[string]*template.Template
	loc    *time.Location
	clock  func() time.Time

	mu    sync.Mutex
	phase livePhase
	me    coreclient.Me
	fails int // failed second steps since the password step; the server ends the sign-in at 5

	// The lock (Nicky, 2026-11-20: a stale page must not stay on screen).
	lastActive time.Time // last thing the user did
	signedInAt time.Time

	// The clinic and email of the last completed sign-in, offered on the
	// sign-in page until rememberUntil (Nicky, 2026-11-20: for the 10-hour
	// window). In memory only: never the password, never on disk.
	pending       signinView
	remembered    signinView
	rememberUntil time.Time
}

// secondFailLimit mirrors the server's limit: five failed second steps end
// the sign-in, and every later code fails even when it is right.
const secondFailLimit = 5

// secondFailed counts a failed second step and reports whether the server
// has now ended the sign-in, in which case the window starts over.
func (h *liveHandler) secondFailed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fails++
	if h.fails >= secondFailLimit {
		h.phase, h.me, h.fails = liveSignedOut, coreclient.Me{}, 0
		return true
	}
	return false
}

func newLiveHandler(api liveAPI, loc *time.Location) *liveHandler {
	if loc == nil {
		loc = time.Local
	}
	h := &liveHandler{api: api, loc: loc, clock: time.Now, tmpl: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"clock": func(t time.Time) string { return t.In(h.loc).Format("15:04") },
		"day":   func(t time.Time) string { return t.In(h.loc).Format("Mon 2 Jan") },
		"stamp": func(t time.Time) string { return t.In(h.loc).Format("2 Jan 2006 15:04") },
		// The customer statuses the server takes; "inactive" is shown with
		// today's clinic label until the window reads the layer's words.
		"statuses":    func() []string { return []string{"active", "inactive", "archived"} },
		"statusLabel": statusLabel,
		"stampp": func(t *time.Time) string {
			if t == nil {
				return ""
			}
			return t.In(h.loc).Format("2 Jan 2006 15:04")
		},
	}
	for name, body := range livePages {
		h.tmpl[name] = template.Must(template.New(name).Funcs(funcs).Parse(liveLayout + body))
	}
	return h
}

func (h *liveHandler) state() (livePhase, coreclient.Me) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.phase, h.me
}

func (h *liveHandler) setPhase(p livePhase, me coreclient.Me) {
	h.mu.Lock()
	h.phase, h.me = p, me
	h.mu.Unlock()
	if p != liveSignedIn {
		h.forgetMadeLinks() // a held one-time portal link never outlives the sign-in
	}
}

// pageData is what every page gets; Data is the page's own.
type pageView struct {
	Title  string
	Me     coreclient.Me
	Nav    string
	Error  string
	Notice string
	Data   any
	// Links are the module nav links for Me (filled by render).
	Links []navItem
}

func (h *liveHandler) render(w http.ResponseWriter, r *http.Request, page string, v pageView) {
	v.Links = h.navItems(r, v.Me)
	var buf strings.Builder
	if err := h.tmpl[page].ExecuteTemplate(&buf, "layout", v); err != nil {
		writePlain(w, http.StatusInternalServerError, "page error\n")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, buf.String())
	}
}

// friendly turns a server error into words for staff; never the error's
// text.
func friendly(err error) string {
	var api *coreclient.APIError
	if !errors.As(err, &api) {
		return "Cannot reach the server."
	}
	switch api.Status {
	case http.StatusNotFound:
		return "Not found, or not yours to see."
	case http.StatusForbidden:
		return "Your role may not do that."
	case http.StatusConflict:
		return "That clashes with something already saved."
	case http.StatusBadRequest:
		return "Something in the form is not right. Check it and try again."
	case http.StatusUnauthorized:
		return "Your sign-in has ended. Sign in again."
	}
	return "The server could not do that."
}

// signedOutOn reports whether err means the session is gone, and if so
// moves the window to signed out.
func (h *liveHandler) signedOutOn(err error) bool {
	var api *coreclient.APIError
	if errors.As(err, &api) && api.Status == http.StatusUnauthorized {
		h.setPhase(liveSignedOut, coreclient.Me{})
		return true
	}
	return false
}

func (h *liveHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", liveSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	switch r.URL.Path {
	case "/ui/workshop.css":
		serveBytes(w, r, "text/css; charset=utf-8", themedCSS(h.currentTheme()))
		return
	case "/ui/key.js":
		serveBytes(w, r, "text/javascript; charset=utf-8", keyJS)
		return
	case "/ui/session.js":
		serveBytes(w, r, "text/javascript; charset=utf-8", sessionJS)
		return
	case "/brand/lockup.svg":
		serveBytes(w, r, "image/svg+xml", assets.LockupColorSVG)
		return
	case "/brand/lockup-reverse.svg":
		serveBytes(w, r, "image/svg+xml", assets.LockupReverseSVG)
		return
	}

	if r.Method == http.MethodPost {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			writePlain(w, http.StatusForbidden, "forbidden\n")
			return
		}
		limit := int64(4096)
		if strings.HasSuffix(r.URL.Path, "/notes") || strings.HasPrefix(r.URL.Path, "/signin/key") || strings.HasPrefix(r.URL.Path, "/keys/") || strings.HasPrefix(r.URL.Path, "/visit/") {
			limit = 160 << 10
		}
		if strings.HasPrefix(r.URL.Path, "/property/leases/") && strings.HasSuffix(r.URL.Path, "/documents") {
			limit = docsFormLimit // the administrator's scanned pages
		}
		if l := moduleBodyLimit(r.URL.Path); l > limit {
			limit = l
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writePlain(w, http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}

	if r.URL.Path == "/session/state" {
		h.sessionState(w, r)
		return
	}
	if reason := h.lockedReason(h.clock()); reason != "" {
		h.lock()
		redirect(w, "/signin?locked=1")
		return
	}

	phase, _ := h.state()
	if phase == liveSignedIn && !visitPollPath(r.URL.Path) {
		h.touch(h.clock())
	}
	switch {
	case r.URL.Path == "/signin":
		h.signin(w, r)
		return
	case r.URL.Path == "/enroll":
		h.enroll(w, r)
		return
	case r.URL.Path == "/signin/second" || strings.HasPrefix(r.URL.Path, "/signin/key/") || r.URL.Path == "/signin/code":
		if phase != liveSecondFactor {
			redirect(w, "/signin")
			return
		}
		h.second(w, r)
		return
	case r.URL.Path == "/signout" && r.Method == http.MethodPost:
		_ = h.api.Logout(r.Context())
		h.setPhase(liveSignedOut, coreclient.Me{})
		redirect(w, "/signin")
		return
	}
	if phase != liveSignedIn {
		redirect(w, "/signin")
		return
	}
	h.signedIn(w, r)
}

func serveBytes(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

// --- sign-in.

type signinView struct{ Clinic, Email string }

func (h *liveHandler) signin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		msg := ""
		if r.URL.Query().Get("locked") == "1" {
			msg = lockedMessage
		}
		h.render(w, r, "signin", pageView{Title: "Sign in", Error: msg, Data: h.prefill()})
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	clinic := strings.TrimSpace(r.FormValue("clinic"))
	email := strings.TrimSpace(r.FormValue("email"))
	pw := r.FormValue("password")
	back := signinView{Clinic: clinic, Email: email}
	if clinic == "" || email == "" || pw == "" {
		h.render(w, r, "signin", pageView{Title: "Sign in", Error: "Fill in all three fields.", Data: back})
		return
	}
	if _, err := h.api.Login(r.Context(), clinic, email, pw); err != nil {
		msg := "Sign-in failed. Check the details and try again."
		var api *coreclient.APIError
		if !errors.As(err, &api) {
			msg = "Cannot reach the server."
		}
		h.render(w, r, "signin", pageView{Title: "Sign in", Error: msg, Data: back})
		return
	}
	h.setPhase(liveSecondFactor, coreclient.Me{})
	h.mu.Lock()
	h.fails = 0
	h.pending = signinView{Clinic: clinic, Email: email}
	h.mu.Unlock()
	redirect(w, "/signin/second")
}

func (h *liveHandler) finishSignin(ctx context.Context) error {
	me, err := h.api.Me(ctx)
	if err != nil {
		return err
	}
	h.setPhase(liveSignedIn, me)
	now := h.clock()
	h.mu.Lock()
	h.lastActive, h.signedInAt = now, now
	h.remembered, h.rememberUntil = h.pending, now.Add(lockLife)
	h.mu.Unlock()
	return nil
}

// second serves the second step: the security key (through key.js) or the
// authenticator-app code.
func (h *liveHandler) second(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch {
	case r.URL.Path == "/signin/second":
		h.render(w, r, "second", pageView{Title: "Second step"})
	case r.URL.Path == "/signin/code" && r.Method == http.MethodPost:
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		code := strings.TrimSpace(r.FormValue("code"))
		if code == "" {
			h.render(w, r, "second", pageView{Title: "Second step", Error: "Fill in the code."})
			return
		}
		if err := h.api.VerifyMFA(ctx, code); err != nil {
			if h.secondFailed() {
				h.render(w, r, "signin", pageView{Title: "Sign in", Error: endedMsg, Data: h.prefill()})
				return
			}
			h.render(w, r, "second", pageView{Title: "Second step", Error: "That code did not work. Check it is the current one from the right entry in your app."})
			return
		}
		if err := h.finishSignin(ctx); err != nil {
			h.render(w, r, "second", pageView{Title: "Second step", Error: friendly(err)})
			return
		}
		redirect(w, "/")
	case r.URL.Path == "/signin/key/begin" && r.Method == http.MethodPost:
		opts, err := h.api.KeyMFABegin(ctx)
		if err != nil {
			if h.secondFailed() {
				writeJSONReply(w, http.StatusUnauthorized, map[string]string{"error": endedMsg, "next": "/signin"})
				return
			}
			writeJSONReply(w, http.StatusUnauthorized, map[string]string{"error": "No security key is set up for you yet. Use your code, then add a key on the Security keys page."})
			return
		}
		writeRaw(w, http.StatusOK, opts)
	case r.URL.Path == "/signin/key/finish" && r.Method == http.MethodPost:
		raw, err := io.ReadAll(r.Body)
		if err != nil || !json.Valid(raw) {
			writeJSONReply(w, http.StatusBadRequest, map[string]string{"error": "The key's answer did not arrive."})
			return
		}
		if err := h.api.KeyMFAFinish(ctx, raw); err != nil {
			if h.secondFailed() {
				writeJSONReply(w, http.StatusUnauthorized, map[string]string{"error": endedMsg, "next": "/signin"})
				return
			}
			writeJSONReply(w, http.StatusUnauthorized, map[string]string{"error": "That key did not work. Try again, or use your code."})
			return
		}
		if err := h.finishSignin(ctx); err != nil {
			writeJSONReply(w, http.StatusUnauthorized, map[string]string{"error": friendly(err)})
			return
		}
		writeJSONReply(w, http.StatusOK, map[string]string{"next": "/"})
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func writeJSONReply(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	writeRaw(w, status, b)
}

func writeRaw(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// --- signed-in pages.

func (h *liveHandler) signedIn(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/settings":
		h.settingsPage(w, r, "", "")
	case strings.HasPrefix(path, "/settings/") && r.Method == http.MethodPost:
		h.settingsAction(w, r, strings.TrimPrefix(path, "/settings/"))
	case path == "/staff":
		h.staffPage(w, r, "", nil, "")
	case strings.HasPrefix(path, "/staff/") && r.Method == http.MethodPost:
		h.staffAction(w, r, strings.TrimPrefix(path, "/staff/"))
	case path == "/backup":
		h.backupPage(w, r)
	case path == "/keys":
		h.keysPage(w, r, "", "")
	case strings.HasPrefix(path, "/keys/") && r.Method == http.MethodPost:
		h.keyAction(w, r, strings.TrimPrefix(path, "/keys/"))
	case h.serveModule(w, r):
		// A module's page (window_modules.go).
	case path == "/":
		// No module claims the home page: the core's own landing is the
		// settings page.
		h.settingsPage(w, r, "", "")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// fail shows an error on the clients page, or the sign-in page when the
// session is gone.
func (h *liveHandler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if h.signedOutOn(err) {
		h.render(w, r, "signin", pageView{Title: "Sign in", Error: friendly(err), Data: h.prefill()})
		return
	}
	_, me := h.state()
	h.render(w, r, "message", pageView{Title: "Bedstone", Me: me, Error: friendly(err)})
}

type clientsView struct {
	Clients                      []coreclient.ClientSummary
	Active, Discharged, Archived int
	Pending                      int
	CanCreate                    bool
}

func (h *liveHandler) clientsPage(w http.ResponseWriter, r *http.Request) {
	_, me := h.state()
	list, err := h.api.Clients(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := clientsView{Clients: list, CanCreate: me.Role == "admin" || me.Role == "front_desk"}
	for _, c := range list {
		switch c.Status {
		case "active":
			v.Active++
		case "inactive":
			v.Discharged++
		case "archived":
			v.Archived++
		}
	}
	if pending, err := h.api.PendingCareTeam(r.Context()); err == nil {
		v.Pending = len(pending)
	}
	h.render(w, r, "clients", pageView{Title: "Clients", Me: me, Nav: "clients", Notice: r.URL.Query().Get("notice"), Data: v})
}

// formClient reads the client form.
func formClient(r *http.Request) coreclient.ClientRecord {
	rec := coreclient.ClientRecord{
		LegalName: strings.TrimSpace(r.FormValue("legal_name")), PreferredName: strings.TrimSpace(r.FormValue("preferred_name")),
		Pronouns: strings.TrimSpace(r.FormValue("pronouns")), DateOfBirth: strings.TrimSpace(r.FormValue("date_of_birth")),
		Phone: strings.TrimSpace(r.FormValue("phone")), Email: strings.TrimSpace(r.FormValue("email")),
		AddressLine1: strings.TrimSpace(r.FormValue("address_line1")), AddressLine2: strings.TrimSpace(r.FormValue("address_line2")),
		City: strings.TrimSpace(r.FormValue("city")), Region: strings.TrimSpace(r.FormValue("region")),
		PostalCode:            strings.TrimSpace(r.FormValue("postal_code")),
		EmergencyName:         strings.TrimSpace(r.FormValue("emergency_name")),
		EmergencyRelationship: strings.TrimSpace(r.FormValue("emergency_relationship")),
		EmergencyPhone:        strings.TrimSpace(r.FormValue("emergency_phone")),
		AllowVoicemail:        r.FormValue("allow_voicemail") == "on",
		ReminderChannels:      []string{},
		Synthetic:             true,
	}
	for _, ch := range []string{"email", "sms"} {
		if r.FormValue("remind_"+ch) == "on" {
			rec.ReminderChannels = append(rec.ReminderChannels, ch)
		}
	}
	return rec
}

func (h *liveHandler) newClient(w http.ResponseWriter, r *http.Request) {
	_, me := h.state()
	if r.Method != http.MethodPost {
		h.render(w, r, "clientform", pageView{Title: "New client", Me: me, Nav: "clients", Data: coreclient.ClientRecord{}})
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	rec := formClient(r)
	if rec.LegalName == "" {
		h.render(w, r, "clientform", pageView{Title: "New client", Me: me, Nav: "clients", Error: "Fill in the legal name.", Data: rec})
		return
	}
	id, err := h.api.CreateClient(r.Context(), rec)
	if err != nil {
		if h.signedOutOn(err) {
			redirect(w, "/signin")
			return
		}
		h.render(w, r, "clientform", pageView{Title: "New client", Me: me, Nav: "clients", Error: friendly(err), Data: rec})
		return
	}
	redirect(w, "/clients/"+url.PathEscape(id)+"?notice=Saved.")
}

type memberView struct {
	coreclient.Member
	Name string
}

type noteView struct {
	coreclient.Note
	Author    string
	Addendums []noteView
}

type chartView struct {
	Client      coreclient.ClientRecord
	Team        []memberView
	TeamError   string
	Notes       []noteView
	NotesError  string
	Clinicians  []coreclient.Staff
	IsAdmin     bool
	CanEdit     bool
	CanWrite    bool
	Today       string
	Upcoming    []coreclient.Appointment
	UpcomingErr string
}

func (h *liveHandler) clientRoutes(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if action != "" {
			writePlain(w, http.StatusNotFound, "not found\n")
			return
		}
		h.chart(w, r, id, "", r.URL.Query().Get("notice"))
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	var err error
	notice := "Saved."
	switch action {
	case "edit":
		rec := formClient(r)
		rec.ID = id
		if rec.LegalName == "" {
			h.chart(w, r, id, "Fill in the legal name.", "")
			return
		}
		err = h.api.UpdateClient(ctx, rec)
	case "status":
		err = h.api.SetClientStatus(ctx, id, r.FormValue("status"))
	case "notes":
		kind := "session"
		amends := strings.TrimSpace(r.FormValue("amends"))
		if amends != "" {
			kind = "addendum"
		}
		body := strings.TrimSpace(r.FormValue("body"))
		if body == "" {
			h.chart(w, r, id, "Write the note first.", "")
			return
		}
		_, err = h.api.WriteNote(ctx, id, kind, amends, strings.TrimSpace(r.FormValue("session_date")), body)
		notice = "Note saved. It cannot be changed; add an addendum to correct it."
	case "care-team":
		_, err = h.api.AddToCareTeam(ctx, id, r.FormValue("clinician_id"))
		notice = "Added to the care team."
	case "care-team/end":
		err = h.api.EndCareTeam(ctx, r.FormValue("member_id"))
		notice = "Removed from the care team."
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		if h.signedOutOn(err) {
			redirect(w, "/signin")
			return
		}
		h.chart(w, r, id, friendly(err), "")
		return
	}
	redirect(w, "/clients/"+url.PathEscape(id)+"?notice="+url.QueryEscape(notice))
}

func (h *liveHandler) chart(w http.ResponseWriter, r *http.Request, id, errMsg, notice string) {
	ctx := r.Context()
	_, me := h.state()
	rec, err := h.api.GetClient(ctx, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := chartView{Client: rec, IsAdmin: me.Role == "admin", CanEdit: me.Role == "admin" || me.Role == "front_desk" || me.Role == "clinician",
		CanWrite: me.Role == "clinician", Today: h.clock().In(h.loc).Format("2006-01-02")}
	staff, _ := h.api.Staff(ctx)
	names := map[string]string{}
	for _, s := range staff {
		names[s.ID] = s.DisplayName
		if s.Role == "clinician" {
			v.Clinicians = append(v.Clinicians, s)
		}
	}
	if team, err := h.api.CareTeam(ctx, id); err == nil {
		for _, m := range team {
			v.Team = append(v.Team, memberView{Member: m, Name: nameOr(names, m.ClinicianID)})
		}
	} else {
		v.TeamError = friendly(err)
	}
	if notes, err := h.api.Notes(ctx, id); err == nil {
		v.Notes = threadNotes(notes, names)
	} else {
		v.NotesError = friendly(err)
	}
	now := h.clock()
	if sched, err := h.api.ScheduleRange(ctx, "", now.Add(-24*time.Hour), now.Add(30*24*time.Hour)); err == nil {
		for _, a := range sched.Appointments {
			if a.ClientID == id && a.Status != "cancelled" && a.Status != "late_cancelled" {
				v.Upcoming = append(v.Upcoming, a)
			}
		}
	} else {
		v.UpcomingErr = friendly(err)
	}
	h.render(w, r, "chart", pageView{Title: displayName(rec), Me: me, Nav: "clients", Error: errMsg, Notice: notice, Data: v})
}

func nameOr(names map[string]string, id string) string {
	if n, ok := names[id]; ok {
		return n
	}
	return "Staff member"
}

func displayName(c coreclient.ClientRecord) string {
	if c.PreferredName != "" {
		return c.PreferredName + " (" + c.LegalName + ")"
	}
	return c.LegalName
}

// threadNotes puts each addendum under the note it amends, newest note
// first.
func threadNotes(list []coreclient.Note, names map[string]string) []noteView {
	byID := map[string]int{}
	var out []noteView
	for _, n := range list {
		if n.Kind == "session" {
			byID[n.ID] = len(out)
			out = append(out, noteView{Note: n, Author: nameOr(names, n.AuthorUserID)})
		}
	}
	for _, n := range list {
		if n.Kind == "addendum" {
			if i, ok := byID[n.AmendsNoteID]; ok {
				out[i].Addendums = append(out[i].Addendums, noteView{Note: n, Author: nameOr(names, n.AuthorUserID)})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// --- schedule.

type apptView struct {
	coreclient.Appointment
	Client    string
	Clinician string
	Type      string
	Final     bool
}

type scheduleView struct {
	Day, Prev, Next string
	DayLabel        string
	Clinician       string
	Clinicians      []coreclient.Staff
	Appointments    []apptView
	Busy            []coreclient.Busy
	Clients         []coreclient.ClientSummary
	Types           []coreclient.AppointmentType
	CanBook         bool
}

func (h *liveHandler) schedulePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, me := h.state()
	q := r.URL.Query()
	day, err := time.ParseInLocation("2006-01-02", q.Get("day"), h.loc)
	if err != nil {
		n := h.clock().In(h.loc)
		day = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, h.loc)
	}
	clinician := q.Get("clinician")
	if me.Role == "clinician" && clinician == "" {
		clinician = me.UserID
	}
	sched, err := h.api.ScheduleRange(ctx, clinician, day, day.AddDate(0, 0, 1))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	staff, _ := h.api.Staff(ctx)
	clients, _ := h.api.Clients(ctx)
	types, _ := h.api.AppointmentTypes(ctx)
	names, clientNames, typeNames := map[string]string{}, map[string]string{}, map[string]string{}
	v := scheduleView{Day: day.Format("2006-01-02"), Prev: day.AddDate(0, 0, -1).Format("2006-01-02"),
		Next: day.AddDate(0, 0, 1).Format("2006-01-02"), DayLabel: day.Format("Monday 2 January 2006"),
		Clinician: clinician, Clients: activeOnly(clients), Types: types, Busy: sched.Busy,
		CanBook: me.Role == "admin" || me.Role == "front_desk" || me.Role == "clinician"}
	for _, s := range staff {
		names[s.ID] = s.DisplayName
		if s.Role == "clinician" {
			v.Clinicians = append(v.Clinicians, s)
		}
	}
	for _, c := range clients {
		clientNames[c.ID] = c.FullName()
	}
	for _, t := range types {
		typeNames[t.ID] = t.Name
	}
	for _, a := range sched.Appointments {
		final := a.Status == "cancelled" || a.Status == "late_cancelled" || a.Status == "attended" || a.Status == "no_show"
		v.Appointments = append(v.Appointments, apptView{Appointment: a, Client: nameOr(clientNames, a.ClientID),
			Clinician: nameOr(names, a.ClinicianID), Type: typeNames[a.TypeID], Final: final})
	}
	h.render(w, r, "schedule", pageView{Title: "Schedule", Me: me, Nav: "schedule", Notice: q.Get("notice"), Error: q.Get("error"), Data: v})
}

func activeOnly(list []coreclient.ClientSummary) []coreclient.ClientSummary {
	var out []coreclient.ClientSummary
	for _, c := range list {
		if c.Status == "active" {
			out = append(out, c)
		}
	}
	return out
}

// appointmentAction handles book, move, cancel and attendance, then goes
// back to the day.
func (h *liveHandler) appointmentAction(w http.ResponseWriter, r *http.Request, rest string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	back := url.Values{}
	back.Set("day", r.FormValue("day"))
	if c := r.FormValue("back_clinician"); c != "" {
		back.Set("clinician", c)
	}
	at := func(dayField, timeField string) (time.Time, bool) {
		t, err := time.ParseInLocation("2006-01-02 15:04", r.FormValue(dayField)+" "+r.FormValue(timeField), h.loc)
		return t, err == nil
	}
	var err error
	notice := "Saved."
	switch {
	case rest == "book":
		start, ok := at("date", "time")
		minutes := 50
		for _, t := range must(h.api.AppointmentTypes(ctx)) {
			if t.ID == r.FormValue("type_id") {
				minutes = t.Minutes
			}
		}
		if !ok {
			back.Set("error", "Pick a date and a time.")
			redirect(w, "/schedule?"+back.Encode())
			return
		}
		_, err = h.api.Book(ctx, r.FormValue("clinician_id"), r.FormValue("client_id"), r.FormValue("type_id"), start, start.Add(time.Duration(minutes)*time.Minute))
		notice = "Booked."
	case strings.HasSuffix(rest, "/move"):
		start, ok := at("date", "time")
		if !ok {
			back.Set("error", "Pick a date and a time.")
			redirect(w, "/schedule?"+back.Encode())
			return
		}
		minutes := 50
		if m, perr := time.ParseDuration(r.FormValue("minutes") + "m"); perr == nil && m > 0 {
			minutes = int(m / time.Minute)
		}
		_, err = h.api.Move(ctx, strings.TrimSuffix(rest, "/move"), start, start.Add(time.Duration(minutes)*time.Minute))
		notice = "Moved."
	case strings.HasSuffix(rest, "/cancel"):
		_, err = h.api.Cancel(ctx, strings.TrimSuffix(rest, "/cancel"))
		notice = "Cancelled."
	case strings.HasSuffix(rest, "/attendance"):
		_, err = h.api.MarkAttendance(ctx, strings.TrimSuffix(rest, "/attendance"), r.FormValue("attended") == "yes")
		notice = "Attendance recorded."
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		if h.signedOutOn(err) {
			redirect(w, "/signin")
			return
		}
		back.Set("error", friendly(err))
	} else {
		back.Set("notice", notice)
	}
	redirect(w, "/schedule?"+back.Encode())
}

func must[T any](v T, _ error) T { return v }

// --- security keys.

func (h *liveHandler) keysPage(w http.ResponseWriter, r *http.Request, errMsg, notice string) {
	_, me := h.state()
	list, err := h.api.Keys(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if notice == "" {
		notice = r.URL.Query().Get("notice")
	}
	h.render(w, r, "keys", pageView{Title: "Security keys", Me: me, Nav: "keys", Error: errMsg, Notice: notice, Data: list})
}

func (h *liveHandler) keyAction(w http.ResponseWriter, r *http.Request, action string) {
	ctx := r.Context()
	switch action {
	case "begin":
		opts, err := h.api.KeyRegisterBegin(ctx)
		if err != nil {
			writeJSONReply(w, http.StatusBadRequest, map[string]string{"error": friendly(err)})
			return
		}
		writeRaw(w, http.StatusOK, opts)
	case "finish":
		var body struct {
			Name       string          `json:"name"`
			Credential json.RawMessage `json:"credential"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Credential) == 0 {
			writeJSONReply(w, http.StatusBadRequest, map[string]string{"error": "The key's answer did not arrive."})
			return
		}
		if _, err := h.api.KeyRegisterFinish(ctx, body.Name, body.Credential); err != nil {
			writeJSONReply(w, http.StatusBadRequest, map[string]string{"error": friendly(err)})
			return
		}
		writeJSONReply(w, http.StatusOK, map[string]string{"next": "/keys?notice=" + url.QueryEscape("Key added.")})
	case "remove":
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		if err := h.api.RemoveKey(ctx, r.FormValue("id")); err != nil {
			h.keysPage(w, r, friendly(err), "")
			return
		}
		redirect(w, "/keys?notice="+url.QueryEscape("Key removed."))
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// --- backup (admin).

func (h *liveHandler) backupPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, me := h.state()
	if me.Role != "admin" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	var (
		st     coreclient.BackupStatus
		err    error
		notice string
	)
	if r.Method == http.MethodPost {
		if perr := r.ParseForm(); perr != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		switch r.FormValue("action") {
		case "now":
			st, err = h.api.BackupNow(ctx)
			notice = "Backup made."
		case "folder":
			st, err = h.api.SetBackupFolder(ctx, strings.TrimSpace(r.FormValue("dir")))
			notice = "Backup folder saved."
		default:
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		if err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			st, _ = h.api.Backup(ctx)
			h.render(w, r, "backup", pageView{Title: "Backup", Me: me, Nav: "backup", Error: friendly(err), Data: st})
			return
		}
	} else if st, err = h.api.Backup(ctx); err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, "backup", pageView{Title: "Backup", Me: me, Nav: "backup", Notice: notice, Data: st})
}

// endedMsg tells staff the server has ended the sign-in after too many
// failed second steps.
const endedMsg = "Too many tries: that sign-in has ended. Sign in again with your password."

// The window locks itself a little before the server would end the
// session, so client data never stays on screen past it: after
// lockIdle with no activity, or lockLife after sign-in. Locking signs out
// and clears the page; no click is needed (session.js polls /session/state).
const (
	lockIdle = 14 * time.Minute             // the server's idle limit is 15 minutes
	lockLife = 10*time.Hour - 5*time.Minute // the server's sign-in limit is 10 hours (Nicky, 2026-11-20)
)

// lockedReason reports why a signed-in window must lock now, or "".
func (h *liveHandler) lockedReason(now time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase != liveSignedIn {
		return ""
	}
	if now.Sub(h.lastActive) >= lockIdle {
		return "idle"
	}
	if now.Sub(h.signedInAt) >= lockLife {
		return "life"
	}
	return ""
}

// lock signs out, best effort, and leaves the window signed out.
func (h *liveHandler) lock() {
	_ = h.api.Logout(context.Background())
	h.setPhase(liveSignedOut, coreclient.Me{})
}

// touch records user activity.
func (h *liveHandler) touch(now time.Time) {
	h.mu.Lock()
	h.lastActive = now
	h.mu.Unlock()
}

// sessionState answers the page's watcher: whether the window is locked.
// GET only reads; POST (sent on keys, clicks and scrolling, at most once a
// minute) counts as activity and keeps the server session alive. A poll
// never keeps a session alive by itself.
func (h *liveHandler) sessionState(w http.ResponseWriter, r *http.Request) {
	now := h.clock()
	if h.lockedReason(now) != "" {
		h.lock()
	}
	phase, _ := h.state()
	if phase == liveSignedIn && r.Method == http.MethodPost {
		h.touch(now)
		if _, err := h.api.Me(r.Context()); err != nil {
			h.signedOutOn(err)
			phase, _ = h.state()
		}
	}
	writeJSONReply(w, http.StatusOK, map[string]bool{"locked": phase != liveSignedIn})
}

// lockedMessage is shown on the sign-in page after a lock.
const lockedMessage = "Signed out to protect client information: no activity for a while, or the sign-in reached its limit. Sign in again."

// prefill is what the sign-in page offers: the last completed sign-in's
// clinic and email within its window, else the installed clinic only.
func (h *liveHandler) prefill() signinView {
	now := h.clock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.remembered.Email != "" && now.Before(h.rememberUntil) {
		return h.remembered
	}
	return signinView{Clinic: h.clinic}
}

// statusLabel is how the window names a customer status: the neutral
// "inactive" keeps the clinic's label, "discharged" (the server's
// custapi.Words.InactiveLabel for the clinical layer, which the window has
// no way to read yet).
func statusLabel(s string) string {
	if s == "inactive" {
		return "discharged"
	}
	return s
}
