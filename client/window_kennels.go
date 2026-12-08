//go:build !assembly || m_kennels

package main

import "newmill-platform/client/coreclient"

// The kennels module's part of the window, on the record pages
// (live_records.go): runs, stays, the care log and today's board. The
// roles that read it are the server's, mirrored here only to hide the
// link.
func init() {
	registerRecordWindow("kennels", "Boarding", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "maintenance_tech", "clinician":
			return true
		}
		return false
	})
}
