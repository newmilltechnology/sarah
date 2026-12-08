//go:build !assembly || m_druglog

package main

import "newmill-platform/client/coreclient"

// The druglog module's part of the window, on the record pages
// (live_records.go): controlled drugs, containers, the running log and
// witnessed entries. The roles that read it are the server's, mirrored
// here only to hide the link.
func init() {
	registerRecordWindow("druglog", "Drug log", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "clinician":
			return true
		}
		return false
	})
}
