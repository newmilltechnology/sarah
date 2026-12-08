//go:build !assembly || m_equipment

package main

import "newmill-platform/client/coreclient"

// The equipment module's part of the window, on the record pages
// (live_records.go): equipment at customers' sites, its service history,
// service due and warranties. The roles that read it are the server's,
// mirrored here only to hide the link.
func init() {
	registerRecordWindow("equipment", "Equipment", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "maintenance_tech":
			return true
		}
		return false
	})
}
