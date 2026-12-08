//go:build !assembly || m_deadlines

package main

import "newmill-platform/client/coreclient"

// The deadlines module's part of the window, on the record pages
// (live_records.go): matters and engagements and the deadlines under
// each. The roles that read it are the server's, mirrored here only to
// hide the link.
func init() {
	registerRecordWindow("deadlines", "Deadlines", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "clinician", "front_desk":
			return true
		}
		return false
	})
}
