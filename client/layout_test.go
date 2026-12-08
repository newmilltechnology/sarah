package main

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestLayoutDefaultsAndFile(t *testing.T) {
	l := layoutPrefs{}.clean()
	if l.Nav != "sidebar" || l.Density != "comfortable" || l.Width != "full" || l.SideHidden {
		t.Fatalf("defaults: %+v", l)
	}
	if got := (layoutPrefs{Nav: "sideways", Density: "x", Width: "y"}).clean(); got.Nav != "sidebar" || got.Density != "comfortable" || got.Width != "full" {
		t.Fatalf("unknown values kept: %+v", got)
	}
	path := filepath.Join(t.TempDir(), "p.json")
	savePrefs(path, prefs{Theme: "dark", Skin: "slate", Layout: layoutPrefs{Nav: "topbar", NavHidden: []string{"a", "a", ""}}})
	p := loadPrefs(path)
	if p.Theme != "dark" || p.Skin != "slate" || p.Layout.Nav != "topbar" || len(p.Layout.NavHidden) != 1 {
		t.Fatalf("round trip: %+v", p)
	}
}

func TestLayoutCSS(t *testing.T) {
	plain := layoutCSS(layoutPrefs{})
	if !strings.Contains(plain, "form.side-show") || strings.Contains(plain, "Layout: navigation across the top") {
		t.Fatal("the default layout adds more than the controls")
	}
	all := layoutCSS(layoutPrefs{Nav: "topbar", Density: "compact", Width: "centred", SideHidden: true})
	for _, want := range []string{"navigation across the top", "compact density", "centred reading width", "sidebar is hidden"} {
		if !strings.Contains(all, want) {
			t.Errorf("layout CSS lacks %q", want)
		}
	}
}

func TestArrangeNav(t *testing.T) {
	items := []navItem{{Key: "a"}, {Key: "b"}, {Key: "c"}, {Key: "d"}}
	got := arrangeNav(items, layoutPrefs{NavOrder: []string{"c", "a"}, NavHidden: []string{"b"}})
	var keys []string
	for _, it := range got {
		keys = append(keys, it.Key)
	}
	if strings.Join(keys, ",") != "c,a,d" {
		t.Fatalf("order = %v, want c,a,d", keys)
	}
}

func TestLocalBack(t *testing.T) {
	for in, want := range map[string]string{"/schedule": "/schedule", "": "/", "//evil.test": "/", "https://evil.test": "/", "/\\evil": "/"} {
		if got := localBack(in); got != want {
			t.Errorf("localBack(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLayoutSettingsAndMenu(t *testing.T) {
	h, _ := signedIn(t, "admin")
	h.prefs = filepath.Join(t.TempDir(), "prefs.json")
	body := send(h, http.MethodGet, "/settings", nil).Body.String()
	for _, want := range []string{"Top bar", "Compact", "Centred", "Record beside its list", "Menu items", `class="side-toggle"`, `src="/ui/layout.js"`} {
		if !strings.Contains(body, want) {
			t.Errorf("settings lacks %q", want)
		}
	}
	rows := navRows(h.me, h.currentLayout())
	if len(rows) < 2 {
		t.Skip("this build shows fewer than two module links")
	}
	first, second := rows[0], rows[1]

	// Move the second link up, then hide the first one.
	send(h, http.MethodPost, "/settings/layout", url.Values{"key": {second.Key}, "move": {"up"}})
	send(h, http.MethodPost, "/settings/layout", url.Values{"key": {first.Key}, "show": {"no"}})
	l := loadLayout(h.prefs)
	if len(l.NavOrder) == 0 || l.NavOrder[0] != second.Key || len(l.NavHidden) != 1 || l.NavHidden[0] != first.Key {
		t.Fatalf("saved layout: %+v", l)
	}
	page := send(h, http.MethodGet, "/settings", nil).Body.String()
	side := page[:strings.Index(page, `<div class="work">`)]
	if strings.Contains(side, `>`+first.Label+`<`) || !strings.Contains(side, `>`+second.Label) {
		t.Fatal("the menu does not follow the saved order and hidden links")
	}
	if rec := send(h, http.MethodPost, "/settings/layout", url.Values{"key": {"no-such-link"}, "show": {"no"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("hiding an unknown link: status %d", rec.Code)
	}

	// The main form, then hide the menu from a page and come back to it.
	send(h, http.MethodPost, "/settings/layout", url.Values{"nav": {"topbar"}, "density": {"compact"}, "width": {"centred"}, "records": {"one"}})
	rec := send(h, http.MethodPost, "/settings/layout", url.Values{"side": {"hide"}, "back": {"/schedule"}})
	if rec.Header().Get("Location") != "/schedule" {
		t.Fatalf("hide menu went to %q", rec.Header().Get("Location"))
	}
	l = loadLayout(h.prefs)
	if l.Nav != "topbar" || l.Density != "compact" || l.Width != "centred" || !l.SideHidden || l.NavOrder[0] != second.Key {
		t.Fatalf("saved layout after the form: %+v", l)
	}
	css := send(h, http.MethodGet, "/ui/workshop.css", nil).Body.String()
	if !strings.Contains(css, "sidebar is hidden") || !strings.Contains(css, "navigation across the top") {
		t.Fatal("the stylesheet does not carry the layout")
	}
	if rec := send(h, http.MethodPost, "/settings/layout", url.Values{"side": {"show"}, "back": {"//evil.test"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("an outside back went to %q", rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/settings/layout", url.Values{"nav": {"left"}, "density": {"compact"}, "width": {"full"}, "records": {"one"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown navigation: status %d", rec.Code)
	}
	// A skin save keeps the layout.
	send(h, http.MethodPost, "/settings/skin", url.Values{"skin": {"paper"}})
	if l := loadLayout(h.prefs); l.Nav != "topbar" || loadSkin(h.prefs) != "paper" {
		t.Fatal("a skin save lost the layout")
	}
	if js := send(h, http.MethodGet, "/ui/layout.js", nil); js.Code != http.StatusOK || !strings.Contains(js.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("layout.js: %d %q", js.Code, js.Header().Get("Content-Type"))
	}
}

func TestRecordBesideItsList(t *testing.T) {
	h, _ := signedIn(t, "admin")
	h.prefs = filepath.Join(t.TempDir(), "prefs.json")
	if body := send(h, http.MethodGet, "/clients/"+fakeClient, nil).Body.String(); strings.Contains(body, `class="beside"`) {
		t.Fatal("the list shows beside a record by default")
	}
	send(h, http.MethodPost, "/settings/layout", url.Values{"nav": {"sidebar"}, "density": {"comfortable"}, "width": {"full"}, "records": {"beside"}})
	if loadLayout(h.prefs).Records != "beside" {
		t.Fatal("the records choice was not saved")
	}
	body := send(h, http.MethodGet, "/clients/"+fakeClient, nil).Body.String()
	if !strings.Contains(body, `<nav class="beside">`) || !strings.Contains(body, `class="beside-item on" href="/clients/`+fakeClient+`"`) {
		t.Fatal("the client list is not beside the open client, with it marked")
	}
	if !strings.Contains(body, "SYNTH &lt;Alder&gt;") || strings.Contains(body, "SYNTH <Alder>") {
		t.Fatal("a name in the list is not escaped")
	}
	if strings.Index(body, `<nav class="beside">`) > strings.Index(body, "<main>") {
		t.Fatal("the list is not before the record")
	}
}
