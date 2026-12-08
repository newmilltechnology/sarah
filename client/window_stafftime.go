//go:build !assembly || m_stafftime

package main

import (
	"net/http"

	"newmill-platform/client/coreclient"
)

// The staff time module's part of the window: clock in and out, a staff
// member's own timesheet, and for admins the period's timesheets, approval
// and the payroll file (live_stafftime.go). Every build carries it; the
// roles that clock are the server's, mirrored here only to hide the link.
func init() {
	registerWindow(windowModule{
		Name: "stafftime", Show: timeRole,
		Nav:   []navLink{{Key: "time", Label: "Time", Href: "/time"}},
		Match: prefixMatch("/time"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.timeRoutes(w, r) },
	})
}

// timeRole is whether me's role clocks in: everyone on staff but vendors.
func timeRole(me coreclient.Me) bool {
	switch me.Role {
	case "admin", "clinician", "front_desk", "maintenance_tech",
		"instructor", "technician", "attendant", "trainer":
		return true
	}
	return false
}
