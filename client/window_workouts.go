//go:build !assembly || m_workouts

package main

import "newmill-platform/client/coreclient"

// The workouts module's part of the window, on the record pages
// (live_records.go): member assessments, training plans, session logs and
// attendance. The roles that read it are the server's, mirrored here only
// to hide the link.
func init() {
	registerRecordWindow("workouts", "Training", func(me coreclient.Me) bool {
		switch me.Role {
		case "admin", "front_desk", "trainer":
			return true
		}
		return false
	})
}
