package main

import (
	"net/http"
	"strings"

	"newmill-platform/client/coreclient"
)

// The window's module registry (plan v2, 2026-11-22): each module's pages
// register themselves, with their nav links, from their own file; the
// window's core (sign-in, settings, staff, keys, backup) knows none of them.
// A build leaves a module's file out and the module is gone from the window.

// navLink is one entry in the side nav.
type navLink struct {
	Key   string // matched against pageView.Nav to mark the current page
	Label string
	Href  string
	// LabelFor, when set, names the link for me in place of Label (the
	// build's word for its customers).
	LabelFor func(me coreclient.Me) string
	// Count, when set, is a number shown on the link (unread messages); it
	// is asked on every page, so it must be cheap, and an error shows none.
	Count func(h *liveHandler, r *http.Request) int
}

// windowModule is a module's part of the window.
type windowModule struct {
	Name string
	// Nav are the module's side-nav links, shown when Show says so (nil
	// Show: always).
	Nav  []navLink
	Show func(me coreclient.Me) bool
	// Home is true for the module whose page "/" shows; the first
	// registered wins.
	Home bool
	// Match reports whether a path is this module's; Serve answers it.
	Match func(path string) bool
	Serve func(h *liveHandler, w http.ResponseWriter, r *http.Request)
	// BodyLimit, when set, is the largest POST body the module takes on a
	// path (a scanned page, a lease scan); zero leaves the window's default.
	BodyLimit func(path string) int64
	// Background, when set, reports a path the module's pages call on their
	// own (a poll), which is not someone working: it does not hold the idle
	// lock off.
	Background func(path string) bool
}

var windowModules []windowModule

// registerWindow adds a module's pages; each module file calls it from
// init.
func registerWindow(m windowModule) {
	if m.Name == "" || m.Match == nil || m.Serve == nil {
		panic("window: bad module " + m.Name)
	}
	for _, x := range windowModules {
		if x.Name == m.Name {
			panic("window: module registered twice: " + m.Name)
		}
	}
	windowModules = append(windowModules, m)
}

// prefixMatch matches a path that is p, or below p + "/".
func prefixMatch(ps ...string) func(string) bool {
	return func(path string) bool {
		for _, p := range ps {
			if path == p || strings.HasPrefix(path, p+"/") {
				return true
			}
		}
		return false
	}
}

// navFor is the module nav links me sees, in registration order.
func navFor(me coreclient.Me) []navLink {
	var out []navLink
	for _, m := range windowModules {
		if m.Show != nil && !m.Show(me) {
			continue
		}
		out = append(out, m.Nav...)
	}
	return out
}

// serveModule answers a signed-in path from the module that claims it;
// false when none does.
func (h *liveHandler) serveModule(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	for _, m := range windowModules {
		if (path == "/" && m.Home) || (path != "/" && m.Match(path)) {
			m.Serve(h, w, r)
			return true
		}
	}
	return false
}

// notPropertyBuild keeps the clinic modules' links out of a property build
// until the builds leave those modules out altogether (plan v2 step 7).
func notPropertyBuild(me coreclient.Me) bool { return me.Build != "property" }

// navItem is a nav link as a page shows it.
type navItem struct {
	Key, Label, Href string
	Badge            int
}

// navItems is navFor with each link's count asked.
func (h *liveHandler) navItems(r *http.Request, me coreclient.Me) []navItem {
	var out []navItem
	for _, l := range navFor(me) {
		it := navItem{Key: l.Key, Label: l.Label, Href: l.Href}
		if l.LabelFor != nil {
			it.Label = l.LabelFor(me)
		}
		if l.Count != nil && me.UserID != "" {
			if n := l.Count(h, r); n > 0 {
				it.Badge = n
			}
		}
		out = append(out, it)
	}
	return out
}

// moduleBodyLimit is the largest body a module allows on path; zero if none
// says.
func moduleBodyLimit(path string) int64 {
	var max int64
	for _, m := range windowModules {
		if m.BodyLimit != nil && m.Match(path) {
			if l := m.BodyLimit(path); l > max {
				max = l
			}
		}
	}
	return max
}

// backgroundPath reports whether a module says path is a call its pages
// make on their own, which does not count as input.
func backgroundPath(path string) bool {
	for _, m := range windowModules {
		if m.Background != nil && m.Match(path) && m.Background(path) {
			return true
		}
	}
	return false
}
