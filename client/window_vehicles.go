//go:build !assembly || m_vehicles

package main

import "newmill-platform/client/coreclient"

// The vehicles module's part of the window, on the record pages
// (live_records.go): the shop's vehicles, odometer readings, history and
// service due. The roles that read it are the server's, mirrored here
// only to hide the link.
func init() {
	registerRecordWindow("vehicles", "Vehicles", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "maintenance_tech":
			return true
		}
		return false
	})
}
