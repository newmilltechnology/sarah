//go:build !assembly || m_estimates

package main

import "net/http"

// The Estimates module's part of the window: Good Faith Estimates,
// superbills and billing setup (live_estimates.go).
func init() {
	registerWindow(windowModule{
		Name: "estimates", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "estimates", Label: "Estimates", Href: "/estimates"}},
		Match: prefixMatch("/estimates"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.estimatesRoutes(w, r) },
	})
}
