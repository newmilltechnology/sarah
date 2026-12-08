package main

import (
	"embed"
	"strings"
)

// Showcase skins (Nicky, 2026-12-07: "at least 6 different skins ... to
// show that there are options other than the NMT skin"). A skin is a
// per-window preference, like the colour scheme: New Mill stays the house
// look and the default. Every other skin is workshop.css, then
// ui/skins/base.css, then the skin's own file; the skin files set tokens
// only, base.css applies them. ui/skins/picker.css (the Settings swatches)
// is served with every skin, the house look included, and keeps their
// colours out of workshop.css. The Appearance setting (system, dark or
// light) applies to every skin.

//go:embed ui/skins/*.css
var skinFiles embed.FS

// skin names one look for the Appearance setting.
type skin struct {
	Key, Name, Note string
}

// defaultSkin is the house look: workshop.css alone.
const defaultSkin = "newmill"

// skins are the looks a user may pick, house look first.
var skins = []skin{
	{defaultSkin, "New Mill", "The house look: black, brass and cream."},
	{"slate", "Slate", "Quiet and dense, warm greys and one indigo accent."},
	{"harbor", "Harbor", "Crisp and trustworthy, navy ink and harbour blue."},
	{"paper", "Paper", "Calm and document-like, warm white and serif headings."},
	{"meadow", "Meadow", "Friendly and soft, tonal greens and rounded shapes."},
	{"clear", "Clear", "Light and native, a frosted sidebar and system blue."},
	{"ember", "Ember", "Bold, deep charcoal and a coral-to-amber accent."},
}

// buildSkins is the look a build starts in: the swim school build starts
// in Meadow (Nicky, 2026-12-08). A user's own pick in Settings always wins; every other build
// starts in the house look.
var buildSkins = map[string]string{"swimschool": "meadow"}

func validSkin(k string) bool {
	for _, s := range skins {
		if s.Key == k {
			return true
		}
	}
	return false
}

// skinCSS is the stylesheet for a skin before the colour scheme is applied.
// An unknown or missing skin is the house look.
func skinCSS(key string) string {
	css := string(workshopCSS)
	if picker, err := skinFiles.ReadFile("ui/skins/picker.css"); err == nil {
		css += "\n" + string(picker)
	}
	if key == defaultSkin || !validSkin(key) {
		return css
	}
	base, err := skinFiles.ReadFile("ui/skins/base.css")
	if err != nil {
		return css
	}
	own, err := skinFiles.ReadFile("ui/skins/" + key + ".css")
	if err != nil {
		return css
	}
	var b strings.Builder
	b.WriteString(css)
	b.WriteString("\n")
	b.Write(base)
	b.WriteString("\n")
	b.Write(own)
	return b.String()
}

// pickSkin is the look the window shows: the user's own pick, else the
// look of the build signed in to, else the look the last build signed in
// to started in (the sign-in page), else the house look.
func pickSkin(own, build, lastBuild string) string {
	if validSkin(own) {
		return own
	}
	if s, ok := buildSkins[build]; ok && validSkin(s) {
		return s
	}
	if build == "" && validSkin(lastBuild) {
		return lastBuild
	}
	return defaultSkin
}
