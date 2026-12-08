//go:build !assembly || m_volunteers

package main

import "newmill-platform/client/coreclient"

// The volunteers module's part of the window, on the record pages
// (live_records.go): teams, shifts, signups, gaps and volunteer hours.
// The roles that read it are the server's, mirrored here only to hide the
// link.
func init() {
	registerRecordWindow("volunteers", "Volunteers", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk":
			return true
		}
		return false
	})
}
