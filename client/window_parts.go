//go:build !assembly || m_parts

package main

import "newmill-platform/client/coreclient"

// The parts module's part of the window, on the record pages
// (live_records.go): the parts list at the shop's own prices, stock
// movements and reorders. The roles that read it are the server's,
// mirrored here only to hide the link.
func init() {
	registerRecordWindow("parts", "Parts", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "maintenance_tech":
			return true
		}
		return false
	})
}
