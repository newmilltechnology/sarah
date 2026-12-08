package main

import (
	"embed"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"newmill-platform/client/coreclient"
)

// Layout choices (Nicky, 2026-12-08: "Is there any ability for a user to
// reconfigure layout as well?"). Per computer, like the skin, saved in the
// same preference file, and they apply under every skin: navigation along
// the side or the top, comfortable or compact density, full or centred
// width, the sidebar hidden (Ctrl+\), the sidebar's module links put in
// the user's own order, some hidden, and a record opened beside its list
// (list and detail, on Clients first; Nicky's pick, 2026-12-08). Settings and
// Staff always stay, so the way back is never hidden.

//go:embed ui/layout/*.css
var layoutFiles embed.FS

//go:embed ui/layout.js
var layoutJS []byte

// layoutPrefs is the layout part of the preference file; empty values are
// the defaults (sidebar, comfortable, full width, shown).
type layoutPrefs struct {
	Nav        string   `json:"nav,omitempty"`
	Density    string   `json:"density,omitempty"`
	Width      string   `json:"width,omitempty"`
	SideHidden bool     `json:"side_hidden,omitempty"`
	Records    string   `json:"records,omitempty"`
	NavOrder   []string `json:"nav_order,omitempty"`
	NavHidden  []string `json:"nav_hidden,omitempty"`
}

// choice is one option of a layout setting.
type choice struct{ Value, Label string }

var (
	navChoices     = []choice{{"sidebar", "Sidebar"}, {"topbar", "Top bar"}}
	densityChoices = []choice{{"comfortable", "Comfortable"}, {"compact", "Compact"}}
	widthChoices   = []choice{{"full", "Full width"}, {"centred", "Centred"}}
	recordChoices  = []choice{{"one", "One page at a time"}, {"beside", "Record beside its list"}}
)

func validChoice(list []choice, v string) bool {
	for _, c := range list {
		if c.Value == v {
			return true
		}
	}
	return false
}

// clean drops unknown values and keeps the lists short and unique.
func (l layoutPrefs) clean() layoutPrefs {
	if !validChoice(navChoices, l.Nav) {
		l.Nav = "sidebar"
	}
	if !validChoice(densityChoices, l.Density) {
		l.Density = "comfortable"
	}
	if !validChoice(widthChoices, l.Width) {
		l.Width = "full"
	}
	if !validChoice(recordChoices, l.Records) {
		l.Records = "one"
	}
	l.NavOrder = uniqueKeys(l.NavOrder)
	l.NavHidden = uniqueKeys(l.NavHidden)
	return l
}

func uniqueKeys(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range in {
		if k == "" || len(k) > 64 || seen[k] || len(out) >= 64 {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// layoutCSS is what the layout adds after the look's stylesheet.
func layoutCSS(l layoutPrefs) string {
	l = l.clean()
	files := []string{"layout.css"}
	if l.Density == "compact" {
		files = append(files, "compact.css")
	}
	if l.Width == "centred" {
		files = append(files, "centred.css")
	}
	// The top bar comes after compact, whose narrower sidebar it replaces.
	if l.Nav == "topbar" {
		files = append(files, "topbar.css")
	}
	if l.SideHidden {
		files = append(files, "sidehidden.css")
	}
	var b strings.Builder
	for _, f := range files {
		if css, err := layoutFiles.ReadFile("ui/layout/" + f); err == nil {
			b.WriteString("\n")
			b.Write(css)
		}
	}
	return b.String()
}

// stylesheet is the whole stylesheet the window serves.
func (h *liveHandler) stylesheet() []byte {
	css := themedCSS(h.currentTheme(), h.currentSkin())
	return append(css, []byte(layoutCSS(h.currentLayout()))...)
}

func (h *liveHandler) currentLayout() layoutPrefs {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.layout.clean()
}

// arrangeNav puts the links in the user's order and drops the hidden ones.
// Links the order does not name keep their place after the named ones.
func arrangeNav(items []navItem, l layoutPrefs) []navItem {
	pos := map[string]int{}
	for i, k := range l.NavOrder {
		pos[k] = i
	}
	hidden := map[string]bool{}
	for _, k := range l.NavHidden {
		hidden[k] = true
	}
	out := make([]navItem, 0, len(items))
	for _, it := range items {
		if !hidden[it.Key] {
			out = append(out, it)
		}
	}
	rank := func(k string) int {
		if p, ok := pos[k]; ok {
			return p
		}
		return len(pos)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].Key) < rank(out[j].Key) })
	return out
}

// navRow is one module link on the Settings page's list.
type navRow struct {
	Key, Label  string
	Hidden      bool
	First, Last bool
}

// navRows lists every link this user may have, in their order, hidden ones
// included.
func navRows(me coreclient.Me, l layoutPrefs) []navRow {
	var all []navItem
	for _, n := range navFor(me) {
		all = append(all, navItem{Key: n.Key, Label: n.Label})
	}
	ordered := arrangeNav(all, layoutPrefs{NavOrder: l.NavOrder})
	hidden := map[string]bool{}
	for _, k := range l.NavHidden {
		hidden[k] = true
	}
	rows := make([]navRow, len(ordered))
	for i, it := range ordered {
		rows[i] = navRow{Key: it.Key, Label: it.Label, Hidden: hidden[it.Key], First: i == 0, Last: i == len(ordered)-1}
	}
	return rows
}

// localBack is where a layout button returns to: a path in this window only.
func localBack(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n") || len(s) > 512 {
		return "/"
	}
	return s
}

// layoutAction saves a layout change from the Settings page or the sidebar's
// own button.
func (h *liveHandler) layoutAction(w http.ResponseWriter, r *http.Request, me coreclient.Me) {
	h.mu.Lock()
	l := h.layout.clean()
	h.mu.Unlock()
	back := "/settings?notice=" + url.QueryEscape("Layout saved.")
	switch {
	case r.FormValue("side") != "":
		l.SideHidden = r.FormValue("side") == "hide"
		back = localBack(r.FormValue("back"))
	case r.FormValue("move") != "":
		rows := navRows(me, l)
		keys := make([]string, len(rows))
		at := -1
		for i, row := range rows {
			keys[i] = row.Key
			if row.Key == r.FormValue("key") {
				at = i
			}
		}
		to := at - 1
		if r.FormValue("move") == "down" {
			to = at + 1
		}
		if at < 0 || to < 0 || to >= len(keys) {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		keys[at], keys[to] = keys[to], keys[at]
		l.NavOrder = keys
	case r.FormValue("show") != "":
		key := r.FormValue("key")
		known := false
		for _, row := range navRows(me, l) {
			known = known || row.Key == key
		}
		if !known {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		var keep []string
		for _, k := range l.NavHidden {
			if k != key {
				keep = append(keep, k)
			}
		}
		if r.FormValue("show") == "no" {
			keep = append(keep, key)
		}
		l.NavHidden = keep
	default:
		nav, density, width, records := r.FormValue("nav"), r.FormValue("density"), r.FormValue("width"), r.FormValue("records")
		if !validChoice(navChoices, nav) || !validChoice(densityChoices, density) || !validChoice(widthChoices, width) || !validChoice(recordChoices, records) {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
		l.Nav, l.Density, l.Width, l.Records = nav, density, width, records
	}
	h.mu.Lock()
	h.layout = l.clean()
	h.mu.Unlock()
	h.savePrefs()
	redirect(w, back)
}

// savePrefs writes the whole preference file from what the window holds.
func (h *liveHandler) savePrefs() {
	h.mu.Lock()
	p := prefs{Theme: h.theme, Skin: h.skin, BuildSkin: h.buildSkin, Layout: h.layout.clean()}
	path := h.prefs
	h.mu.Unlock()
	if !validTheme(p.Theme) {
		p.Theme = "system"
	}
	if !validSkin(p.Skin) {
		p.Skin = ""
	}
	if !validSkin(p.BuildSkin) {
		p.BuildSkin = ""
	}
	savePrefs(path, p)
}

// besidePane is a record list shown beside an open record (list and
// detail). The layout template draws it when a page sets one.
type besidePane struct {
	Title, AllHref string
	Items          []besideItem
}

type besideItem struct {
	Label, Href, Pill, PillClass string
	On                           bool
}

// clientsBeside is the client list beside a client's chart, when this
// computer's layout asks for it; nil otherwise, or when the list cannot be
// read (the chart still shows).
func (h *liveHandler) clientsBeside(r *http.Request, openID string) *besidePane {
	if h.currentLayout().Records != "beside" {
		return nil
	}
	list, err := h.api.Clients(r.Context())
	if err != nil {
		return nil
	}
	p := &besidePane{Title: "Clients", AllHref: "/"}
	for _, c := range list {
		label := c.Status
		if c.Status == "inactive" {
			label = "discharged"
		}
		p.Items = append(p.Items, besideItem{Label: c.FullName(), Href: "/clients/" + url.PathEscape(c.ID),
			Pill: label, PillClass: c.Status, On: c.ID == openID})
	}
	return p
}
