package main

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"newmill-platform/client/coreclient"
)

// Settings, staff management and staff sign-up in the window (Nicky,
// 2026-11-20). The core keeps every setting open; a clinic build locks
// what it must, and locked switches show here read-only.

// --- appearance: a per-window preference, never clinic data.

// themes are the colour schemes a user may pick.
var themes = []string{"system", "dark", "light"}

type prefs struct {
	Theme string `json:"theme"`
	// Skin is the user's own pick; "" when they have not picked one.
	Skin string `json:"skin,omitempty"`
	// BuildSkin is the look the last build signed in to starts in, so the
	// sign-in page shows it before the server says which build it is.
	BuildSkin string      `json:"build_skin,omitempty"`
	Layout    layoutPrefs `json:"layout"`
}

// prefsPath is the window's own preference file for this Windows user.
func prefsPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "Bedstone", "window-prefs.json")
}

// loadPrefs reads the preference file; anything missing or unknown is the
// default (Follow Windows, no skin picked: the build's look, or New Mill).
func loadPrefs(path string) prefs {
	p := prefs{Theme: "system"}
	if path == "" {
		return p
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return p
	}
	var got prefs
	if json.Unmarshal(b, &got) != nil {
		return p
	}
	if validTheme(got.Theme) {
		p.Theme = got.Theme
	}
	if validSkin(got.Skin) {
		p.Skin = got.Skin
	}
	if validSkin(got.BuildSkin) {
		p.BuildSkin = got.BuildSkin
	}
	p.Layout = got.Layout.clean()
	return p
}

func loadTheme(path string) string { return loadPrefs(path).Theme }

func loadSkin(path string) string { return loadPrefs(path).Skin }

func loadBuildSkin(path string) string { return loadPrefs(path).BuildSkin }

func loadLayout(path string) layoutPrefs { return loadPrefs(path).Layout }

func savePrefs(path string, p prefs) {
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, _ := json.Marshal(p)
	_ = os.WriteFile(path, b, 0o600)
}

func validTheme(t string) bool {
	for _, x := range themes {
		if x == t {
			return true
		}
	}
	return false
}

// themedCSS is the stylesheet for the chosen skin (skins.go) and scheme: the
// light rules follow Windows ("system"), always apply ("light") or never
// apply ("dark").
func themedCSS(theme, skinKey string) []byte {
	css := skinCSS(skinKey)
	switch theme {
	case "light":
		css = strings.ReplaceAll(css, "@media (prefers-color-scheme: light)", "@media all")
	case "dark":
		css = strings.ReplaceAll(css, "@media (prefers-color-scheme: light)", "@media not all")
	}
	return []byte(css)
}

func (h *liveHandler) currentTheme() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.theme == "" {
		return "system"
	}
	return h.theme
}

func (h *liveHandler) currentSkin() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return pickSkin(h.skin, h.me.Build, h.buildSkin)
}

// --- settings page.

// switchInfo names a clinic security switch for people, and says whether
// this build acts on it yet.
type switchInfo struct {
	Name, Label, Help string
	Wired             bool
}

var switchInfos = []switchInfo{
	{"mfa", "Second sign-in step (2FA)", "On: a password plus a security key or an authenticator code. Off: the password alone.", true},
	{"audit_reads", "Record every read in the audit log", "On: every look at a client record is logged, not only changes.", true},
	{"min_necessary", "Clinicians see only their care-team clients", "On: a clinician sees a client only while on their care team. Off: clinicians may read any client.", true},
	{"idle_logoff", "Sign out when idle", "The window always signs out after 14 minutes idle; this switch is not wired yet.", false},
	{"break_glass_review", "Review emergency access", "Not wired yet.", false},
	{"retention", "Keep records for the full retention period", "Not wired yet.", false},
	{"notification_content", "Keep reminders free of client details", "Not wired yet.", false},
}

type switchRow struct {
	switchInfo
	On     bool
	Locked bool
}

type settingsView struct {
	Themes    []string
	Theme     string
	Skins     []skin
	Skin      string
	Layout    layoutPrefs
	Navs      []navRow
	NavOpts   []choice
	DensOpts  []choice
	WidthOpts []choice
	RecOpts   []choice
	IsAdmin   bool
	HIPAA     bool
	Switches  []switchRow
	SwitchErr string
	Modules   []moduleGroup
}

func (h *liveHandler) settingsPage(w http.ResponseWriter, r *http.Request, errMsg, notice string) {
	ctx := r.Context()
	_, me := h.state()
	v := settingsView{Themes: themes, Theme: h.currentTheme(), Skins: skins, Skin: h.currentSkin(), IsAdmin: me.Role == "admin",
		Layout: h.currentLayout(), NavOpts: navChoices, DensOpts: densityChoices, WidthOpts: widthChoices, RecOpts: recordChoices}
	v.Navs = navRows(me, v.Layout)
	if v.IsAdmin {
		st, err := h.api.SwitchSettings(ctx)
		if err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			v.SwitchErr = friendly(err)
		} else {
			v.HIPAA = st.HIPAACovered
			locked := map[string]bool{}
			for _, l := range st.Locked {
				locked[l] = true
			}
			for _, info := range switchInfos {
				v.Switches = append(v.Switches, switchRow{switchInfo: info, On: st.Switches[info.Name] != "lower", Locked: locked[info.Name]})
			}
		}
	}
	if v.IsAdmin {
		if list, err := h.api.ModuleSettings(ctx); err == nil {
			v.Modules = groupModules(list)
		}
	}
	if notice == "" {
		notice = r.URL.Query().Get("notice")
	}
	h.render(w, r, "settings", pageView{Title: "Settings", Me: me, Nav: "settings", Error: errMsg, Notice: notice, Data: v})
}

func (h *liveHandler) settingsAction(w http.ResponseWriter, r *http.Request, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	switch action {
	case "theme":
		t := r.FormValue("theme")
		if !validTheme(t) {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		h.mu.Lock()
		h.theme = t
		h.mu.Unlock()
		h.savePrefs()
		redirect(w, "/settings?notice="+url.QueryEscape("Colour scheme saved."))
	case "skin":
		k := r.FormValue("skin")
		if !validSkin(k) {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		h.mu.Lock()
		h.skin = k
		h.mu.Unlock()
		h.savePrefs()
		redirect(w, "/settings?notice="+url.QueryEscape("Skin saved."))
	case "layout":
		_, me := h.state()
		h.layoutAction(w, r, me)
	case "module":
		value := r.FormValue("value")
		if r.FormValue("kind") == "bool" {
			value = "false"
			if r.FormValue("value") == "true" {
				value = "true"
			}
		}
		if err := h.api.SetModuleSetting(r.Context(), r.FormValue("key"), value); err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			msg := friendly(err)
			if api, ok := err.(*coreclient.APIError); ok && api.Status == http.StatusForbidden {
				msg = "That setting is locked for this clinic."
			}
			h.settingsPage(w, r, msg, "")
			return
		}
		redirect(w, "/settings?notice="+url.QueryEscape("Setting saved."))
	case "switch":
		level := "full"
		if r.FormValue("on") != "yes" {
			level = "lower"
		}
		if err := h.api.SetSwitch(r.Context(), r.FormValue("name"), level); err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			msg := friendly(err)
			if api, ok := err.(*coreclient.APIError); ok && api.Status == http.StatusForbidden {
				msg = "That switch is locked for this clinic, or a HIPAA-covered clinic may not turn it off."
			}
			h.settingsPage(w, r, msg, "")
			return
		}
		redirect(w, "/settings?notice="+url.QueryEscape("Setting saved."))
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// --- staff page (admin).

type staffView struct {
	Staff []coreclient.StaffMember
	Me    string
	Code  *coreclient.SetupCode
	For   string
}

func (h *liveHandler) staffPage(w http.ResponseWriter, r *http.Request, errMsg string, code *coreclient.SetupCode, forName string) {
	_, me := h.state()
	if me.Role != "admin" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	list, err := h.api.StaffList(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, "staff", pageView{Title: "Staff", Me: me, Nav: "staff", Error: errMsg, Notice: r.URL.Query().Get("notice"),
		Data: staffView{Staff: list, Me: me.UserID, Code: code, For: forName}})
}

func (h *liveHandler) staffAction(w http.ResponseWriter, r *http.Request, rest string) {
	_, me := h.state()
	if me.Role != "admin" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	if rest == "add" {
		name := strings.TrimSpace(r.FormValue("display_name"))
		code, err := h.api.AddStaff(ctx, name, strings.TrimSpace(r.FormValue("email")), r.FormValue("role"))
		if err != nil {
			if h.signedOutOn(err) {
				redirect(w, "/signin")
				return
			}
			h.staffPage(w, r, friendly(err), nil, "")
			return
		}
		h.staffPage(w, r, "", &code, name)
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	code, err := h.api.StaffAction(ctx, parts[0], parts[1])
	if err != nil {
		if h.signedOutOn(err) {
			redirect(w, "/signin")
			return
		}
		h.staffPage(w, r, friendly(err), nil, "")
		return
	}
	if code != nil {
		h.staffPage(w, r, "", code, r.FormValue("name"))
		return
	}
	redirect(w, "/staff?notice="+url.QueryEscape("Saved."))
}

// --- staff sign-up (no session).

type enrollView struct {
	Clinic, Email string
	Ticket        string
	Secret        string
	SecretGroups  string
	URI           string
	QR            template.HTML // an SVG of URI (drawQR); empty if it did not fit
	Done          bool
}

// groupSecret shows a secret in groups of four, easier to type.
func groupSecret(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// qrSVG draws a QR code for the setup link (drawQR, in qr.go); nil leaves
// the typed key alone.
var qrSVG func(text string) template.HTML

func (h *liveHandler) enroll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method != http.MethodPost {
		v := h.prefill()
		h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Data: enrollView{Clinic: v.Clinic}})
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if r.FormValue("ticket") == "" {
		clinic := strings.TrimSpace(r.FormValue("clinic"))
		email := strings.TrimSpace(r.FormValue("email"))
		back := enrollView{Clinic: clinic, Email: email}
		st, err := h.api.StartEnrollment(ctx, clinic, email, r.FormValue("setup_code"))
		if err != nil {
			h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Error: "That setup code did not work. Check the clinic, email and code, or ask your admin for a new code.", Data: back})
			return
		}
		back.Ticket, back.Secret, back.SecretGroups, back.URI = st.Ticket, st.Secret, groupSecret(st.Secret), st.OTPAuthURI
		if qrSVG != nil {
			back.QR = qrSVG(st.OTPAuthURI)
		}
		h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Data: back})
		return
	}
	pw, pw2 := r.FormValue("password"), r.FormValue("password2")
	v := enrollView{Ticket: r.FormValue("ticket"), Secret: r.FormValue("secret"), SecretGroups: groupSecret(r.FormValue("secret")), URI: r.FormValue("uri")}
	if qrSVG != nil && v.URI != "" {
		v.QR = qrSVG(v.URI)
	}
	if pw != pw2 {
		h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Error: "The two passwords are not the same.", Data: v})
		return
	}
	if len([]rune(pw)) < 12 {
		h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Error: "Choose a password of at least 12 characters.", Data: v})
		return
	}
	if err := h.api.FinishEnrollment(ctx, v.Ticket, strings.TrimSpace(r.FormValue("code")), pw); err != nil {
		h.render(w, r, "enroll", pageView{Title: "Set up your sign-in",
			Error: "That code did not match, or the setup timed out. Start again with your setup code.", Data: enrollView{}})
		return
	}
	h.render(w, r, "enroll", pageView{Title: "Set up your sign-in", Data: enrollView{Done: true}})
}

var _ = context.Background

// moduleGroup is one module's settings on the Settings page.
type moduleGroup struct {
	Module string
	Rows   []coreclient.ModuleSetting
}

// groupModules groups settings by module, in the server's key order.
func groupModules(list []coreclient.ModuleSetting) []moduleGroup {
	var out []moduleGroup
	for _, s := range list {
		if len(out) == 0 || out[len(out)-1].Module != s.Module {
			out = append(out, moduleGroup{Module: s.Module})
		}
		out[len(out)-1].Rows = append(out[len(out)-1].Rows, s)
	}
	return out
}
