//go:build !assembly || m_exercises

package main

import "newmill-platform/client/coreclient"

// The exercises module's part of the window, on the record pages
// (live_records.go): home exercise programs, the exercise library and the
// client's log. The roles that read it are the server's, mirrored here
// only to hide the link.
func init() {
	registerRecordWindow("exercises", "Home exercises", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "clinician":
			return true
		}
		return false
	})
}
