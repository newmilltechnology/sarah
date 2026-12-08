//go:build !assembly || m_injectables

package main

import "newmill-platform/client/coreclient"

// The injectables module's part of the window, on the record pages
// (live_records.go): injectable products, lots, expiry and every use,
// with the recall trace. The roles that read it are the server's,
// mirrored here only to hide the link.
func init() {
	registerRecordWindow("injectables", "Injectables", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "clinician":
			return true
		}
		return false
	})
}
