//go:build !assembly || m_construction

package main

import (
	"net/http"

	"newmill-platform/client/coreclient"
)

// The construction module's part of the window: job sites and their
// emergency information, site logs, daily safety checks and the crew board
// (live_construction.go). The roles that work on sites are the server's,
// mirrored here only to hide the links.
func init() {
	registerWindow(windowModule{
		Name: "construction", Show: crewRole,
		Nav: []navLink{
			{Key: "sites", Label: "Sites", Href: "/sites"},
			{Key: "site-logs", Label: "Site logs", Href: "/site-logs"},
			{Key: "safety", Label: "Safety", Href: "/safety"},
			{Key: "board", Label: "Crew board", Href: "/board"},
		},
		Match: prefixMatch("/sites", "/site-logs", "/safety", "/board"),
		// A site log's long fields need more than the window's usual 4 KiB.
		BodyLimit: func(string) int64 { return 256 << 10 },
		Serve:     func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.conRoutes(w, r) },
	})
}

// crewRole is whether me's role works on sites: everyone on staff but
// vendors.
func crewRole(me coreclient.Me) bool {
	switch me.Role {
	case "admin", "clinician", "front_desk", "maintenance_tech":
		return true
	}
	return false
}
