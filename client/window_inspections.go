//go:build !assembly || m_inspections

package main

import "newmill-platform/client/coreclient"

// The inspections module's part of the window, on the record pages
// (live_records.go): digital vehicle inspections, item by item, and the
// work recommended. The roles that read it are the server's, mirrored
// here only to hide the link.
func init() {
	registerRecordWindow("inspections", "Inspections", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "maintenance_tech":
			return true
		}
		return false
	})
}
