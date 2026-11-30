//go:build !assembly || m_portal

package main

import "net/http"

// The portal module's window pages (live_portal.go): appointment
// requests.
func init() {
	registerWindow(windowModule{
		Name: "portal", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "portal", Label: "Portal", Href: "/portal"}},
		Match: prefixMatch("/portal"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.portalRoutes(w, r) },
	})
}
