//go:build !assembly || m_mileage

package main

import (
	"net/http"

	"newmill-platform/client/coreclient"
)

// The mileage module's part of the window: a staff member's own trips in a
// pay period, and for admins each person's totals, marking a period paid
// and the mileage file (live_mileage.go). The roles that log trips are the
// server's, mirrored here only to hide the link.
func init() {
	registerWindow(windowModule{
		Name: "mileage", Show: mileageRole,
		Nav:   []navLink{{Key: "mileage", Label: "Mileage", Href: "/mileage"}},
		Match: prefixMatch("/mileage"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.mileageRoutes(w, r) },
	})
}

// mileageRole is whether me's role logs trips: everyone on staff but
// vendors.
func mileageRole(me coreclient.Me) bool {
	switch me.Role {
	case "admin", "clinician", "front_desk", "maintenance_tech",
		"instructor", "technician", "attendant", "trainer":
		return true
	}
	return false
}
