//go:build !assembly || m_credentials

package main

import "newmill-platform/client/coreclient"

// The credentials module's part of the window, on the record pages
// (live_records.go): staff licences, checks and training, and what
// expires next. The roles that read it are the server's, mirrored here
// only to hide the link.
func init() {
	registerRecordWindow("credentials", "Credentials", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk":
			return true
		}
		return false
	})
}
