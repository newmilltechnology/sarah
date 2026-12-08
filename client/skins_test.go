package main

import (
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/client/coreclient"
)

const lightMedia = "@media (prefers-color-scheme: light)"

// Every listed skin has its file and every skin file is listed.
func TestSkinsListedAndPresent(t *testing.T) {
	listed := map[string]bool{}
	for _, s := range skins {
		listed[s.Key] = true
		if s.Key == defaultSkin {
			continue
		}
		if _, err := skinFiles.ReadFile("ui/skins/" + s.Key + ".css"); err != nil {
			t.Errorf("skin %q has no ui/skins/%s.css", s.Key, s.Key)
		}
		if s.Name == "" || s.Note == "" {
			t.Errorf("skin %q lacks a name or note", s.Key)
		}
	}
	names, _ := fs.Glob(skinFiles, "ui/skins/*.css")
	for _, n := range names {
		k := strings.TrimSuffix(filepath.Base(n), ".css")
		if k == "base" || k == "picker" {
			continue
		}
		if !listed[k] {
			t.Errorf("ui/skins/%s.css is not in the skins list", k)
		}
	}
	if len(skins) < 7 || skins[0].Key != defaultSkin {
		t.Fatalf("want the house look first and at least six more skins, got %d", len(skins))
	}
}

// Each skin sets every token base.css uses, and sets every colour token
// again for Lite.
func TestSkinsSetEveryToken(t *testing.T) {
	base, err := skinFiles.ReadFile("ui/skins/base.css")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`var\((--sk-[a-z0-9-]+)\)`).FindAllStringSubmatch(string(base), -1) {
		used[m[1]] = true
	}
	decl := regexp.MustCompile(`(--sk-[a-z0-9-]+):\s*([^;]+);`)
	for _, s := range skins[1:] {
		b, _ := skinFiles.ReadFile("ui/skins/" + s.Key + ".css")
		css := string(b)
		i := strings.Index(css, lightMedia)
		if i < 0 {
			t.Errorf("%s: no Lite block", s.Key)
			continue
		}
		dark, light := map[string]string{}, map[string]bool{}
		for _, m := range decl.FindAllStringSubmatch(css[:i], -1) {
			dark[m[1]] = m[2]
		}
		for _, m := range decl.FindAllStringSubmatch(css[i:], -1) {
			light[m[1]] = true
		}
		for tok := range used {
			if _, ok := dark[tok]; !ok {
				t.Errorf("%s: %s not set", s.Key, tok)
			}
		}
		for tok, v := range dark {
			colour := strings.HasPrefix(v, "#") || strings.HasPrefix(v, "rgba(") || strings.HasPrefix(v, "linear-gradient(")
			if colour && !light[tok] {
				t.Errorf("%s: colour %s not set again for Lite", s.Key, tok)
			}
		}
	}
}

func TestThemedCSSPerSkin(t *testing.T) {
	house := string(themedCSS("system", defaultSkin))
	if !strings.HasPrefix(house, string(workshopCSS)) || strings.Contains(house, "--sk-page") {
		t.Fatal("the house look is not workshop.css alone")
	}
	if !strings.Contains(house, "span.swatch.sw-ember") {
		t.Fatal("the skin picker's swatches are missing from the house look")
	}
	if string(themedCSS("system", "no-such-skin")) != house {
		t.Fatal("an unknown skin is not the house look")
	}
	for _, s := range skins[1:] {
		css := string(themedCSS("light", s.Key))
		if !strings.Contains(css, "--sk-page") || !strings.Contains(css, "--nm-black: var(--sk-page)") {
			t.Errorf("%s: skin layer missing", s.Key)
		}
		if strings.Contains(css, lightMedia) {
			t.Errorf("%s: Light scheme left a light media query", s.Key)
		}
		if dark := string(themedCSS("dark", s.Key)); strings.Contains(dark, lightMedia) || !strings.Contains(dark, "@media not all") {
			t.Errorf("%s: Dark scheme not applied", s.Key)
		}
	}
}

func TestSkinSettingSavesAndServes(t *testing.T) {
	h, _ := signedIn(t, "clinician")
	h.prefs = filepath.Join(t.TempDir(), "prefs.json")
	body := send(h, http.MethodGet, "/settings", nil).Body.String()
	for _, s := range skins {
		if !strings.Contains(body, `value="`+s.Key+`"`) || !strings.Contains(body, s.Name) {
			t.Errorf("settings lacks skin %q", s.Key)
		}
	}
	if !strings.Contains(body, `value="newmill" checked`) {
		t.Error("the house look is not chosen by default")
	}
	send(h, http.MethodPost, "/settings/theme", url.Values{"theme": {"dark"}})
	if rec := send(h, http.MethodPost, "/settings/skin", url.Values{"skin": {"harbor"}}); rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("saving a skin: status %d", rec.Code)
	}
	if loadSkin(h.prefs) != "harbor" || loadTheme(h.prefs) != "dark" {
		t.Fatalf("prefs after skin: %+v", loadPrefs(h.prefs))
	}
	send(h, http.MethodPost, "/settings/theme", url.Values{"theme": {"light"}})
	if loadSkin(h.prefs) != "harbor" || loadTheme(h.prefs) != "light" {
		t.Fatalf("a theme save lost the skin: %+v", loadPrefs(h.prefs))
	}
	css := send(h, http.MethodGet, "/ui/workshop.css", nil).Body.String()
	if !strings.Contains(css, "Harbor:") || strings.Contains(css, lightMedia) {
		t.Fatal("the window does not serve the chosen skin and scheme")
	}
	if rec := send(h, http.MethodPost, "/settings/skin", url.Values{"skin": {"../base"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown skin: status %d, want 400", rec.Code)
	}
	if loadSkin(h.prefs) != "harbor" {
		t.Fatal("a refused skin changed the saved one")
	}
}

func TestLoadPrefsDefaults(t *testing.T) {
	if p := loadPrefs(""); p.Theme != "system" || p.Skin != "" || pickSkin(p.Skin, "", p.BuildSkin) != defaultSkin {
		t.Fatalf("no file: %+v", p)
	}
	path := filepath.Join(t.TempDir(), "p.json")
	savePrefs(path, prefs{Theme: "dark"})
	if p := loadPrefs(path); p.Theme != "dark" || p.Skin != "" || pickSkin(p.Skin, "clinic", p.BuildSkin) != defaultSkin {
		t.Fatalf("an older file without a skin: %+v", p)
	}
}

// The lockup follows the window's scheme through CSS, not Windows' alone.
func TestLockupFollowsScheme(t *testing.T) {
	h, _ := signedIn(t, "admin")
	body := send(h, http.MethodGet, "/settings", nil).Body.String()
	if strings.Contains(body, "<picture>") || !strings.Contains(body, `class="lockup on-dark"`) || !strings.Contains(body, `class="lockup on-light"`) {
		t.Fatal("the lockup pair is missing")
	}
}

// The swim school build starts in Meadow; a user's own pick wins; the
// sign-in page shows the look of the last build signed in to; any other
// build starts in the house look.
func TestBuildDefaultSkin(t *testing.T) {
	for _, c := range []struct{ own, build, last, want string }{
		{"", "swimschool", "", "meadow"},
		{"harbor", "swimschool", "meadow", "harbor"},
		{"newmill", "swimschool", "meadow", "newmill"},
		{"", "", "meadow", "meadow"},
		{"", "clinic", "meadow", defaultSkin},
		{"", "", "", defaultSkin},
		{"../base", "swimschool", "", "meadow"},
		{"", "", "../base", defaultSkin},
	} {
		if got := pickSkin(c.own, c.build, c.last); got != c.want {
			t.Errorf("pickSkin(%q, %q, %q) = %q, want %q", c.own, c.build, c.last, got, c.want)
		}
	}
	for b, s := range buildSkins {
		if !validSkin(s) {
			t.Errorf("build %s starts in unknown skin %q", b, s)
		}
	}
}

// Signing in to the swim school build remembers Meadow for the next
// sign-in page, and leaves the user's own pick unset.
func TestSignInRemembersTheBuildsSkin(t *testing.T) {
	h, _ := signedIn(t, "front_desk")
	h.prefs = filepath.Join(t.TempDir(), "prefs.json")
	_, me := h.state()
	me.Build = "swimschool"
	h.setPhase(liveSignedIn, me)
	if h.currentSkin() != "meadow" {
		t.Fatalf("swim school build shows %q", h.currentSkin())
	}
	if p := loadPrefs(h.prefs); p.BuildSkin != "meadow" || p.Skin != "" {
		t.Fatalf("prefs after sign-in: %+v", p)
	}
	h.setPhase(liveSignedOut, coreclient.Me{})
	if h.currentSkin() != "meadow" {
		t.Fatalf("the sign-in page shows %q", h.currentSkin())
	}
}
