//go:build !assembly || m_portal

package main

import "net/http"

// The portal module's window pages (live_portal.go): intake links, answers
// and appointment requests. It moves into its module's own build-tagged
// file when the builds are split (plan v2 step 7).
func init() {
	registerWindow(windowModule{
		Name: "portal", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "portal", Label: "Portal", Href: "/portal"}},
		Match: prefixMatch("/portal"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.portalRoutes(w, r) },
	})
}
