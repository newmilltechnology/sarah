//go:build !assembly || m_conflicts

package main

import "newmill-platform/client/coreclient"

// The conflicts module's part of the window, on the record pages
// (live_records.go): the party list and the conflict checks run before a
// new matter. The roles that read it are the server's, mirrored here only
// to hide the link.
func init() {
	registerRecordWindow("conflicts", "Conflicts", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "clinician", "front_desk":
			return true
		}
		return false
	})
}
