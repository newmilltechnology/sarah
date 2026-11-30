//go:build !assembly || m_scheduling

package main

import (
	"net/http"
	"strings"
)

// The scheduling module's part of the window: the schedule and the
// appointment actions. It registers from a package-level variable, as the
// customers module does, so that Schedule stays second in the nav.
var _ = registerSchedulingWindow()

func registerSchedulingWindow() bool {
	registerWindow(windowModule{
		Name: "scheduling", Show: notPropertyBuild,
		Nav: []navLink{{Key: "schedule", Label: "Schedule", Href: "/schedule"}},
		Match: func(path string) bool {
			return path == "/schedule" || strings.HasPrefix(path, "/appointments/")
		},
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) {
			switch path := r.URL.Path; {
			case path == "/schedule":
				h.schedulePage(w, r)
			case strings.HasPrefix(path, "/appointments/") && r.Method == http.MethodPost:
				h.appointmentAction(w, r, strings.TrimPrefix(path, "/appointments/"))
			default:
				writePlain(w, http.StatusNotFound, "not found\n")
			}
		},
	})
	return true
}
