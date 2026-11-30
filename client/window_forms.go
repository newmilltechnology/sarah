//go:build !assembly || m_forms

package main

import (
	"net/http"
	"strings"
)

// The forms module's part of the window: templates and their editor, a
// customer's forms, filling, signing and signing links (live_forms.go).
// Like messaging it shows in the builds whose people are the neutral
// customers module's customers.
func init() {
	registerWindow(windowModule{
		Name: "forms", Show: notPropertyBuild,
		Nav:       []navLink{{Key: "forms", Label: "Forms", Href: "/forms"}},
		Match:     prefixMatch("/forms"),
		Serve:     func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.formsRoutes(w, r) },
		BodyLimit: formsBodyLimit,
	})
}

// formsBodyLimit lets a template's draft and a form's answers through: the
// server takes up to 256 KiB of JSON for each, which form encoding can
// make larger. Every other forms post keeps the window's default.
func formsBodyLimit(path string) int64 {
	if strings.HasSuffix(path, "/draft") || strings.HasSuffix(path, "/answers") {
		return 768 << 10
	}
	return 0
}
