package main

import (
	"newmill-platform/internal/switches"
)

// envBuild is the configuration key the modules read the build's product
// from (module.Context.Server.Build). cmd/server sets it from the
// assembly; a value in the environment is never read.
const envBuild = "NEWMILL_BUILD"

// fullLocks are the protective switches a Full build locks at their full
// level for every clinic the server serves (plan v2: the clinic build
// runs on the Full core): the second sign-in step, minimum necessary and
// what a notification may say. The Settings page shows them read-only and
// the server refuses a change, as NEWMILL_LOCKED_SETTINGS (bedstone-setup
// -locked) locks them today.
var fullLocks = []string{switches.SwitchMFA, switches.SwitchMinNecessary, switches.SwitchNotificationContent}

// lockedFor is the build's locked switches: the configuration's list
// (NEWMILL_LOCKED_SETTINGS), and on a Full build the protective switches
// with them. A Lite build leaves every switch adjustable unless the
// configuration locks it.
func lockedFor(full bool, configured string) []string {
	out := lockedSettings(configured)
	if !full {
		return out
	}
	have := map[string]bool{}
	for _, l := range out {
		have[l] = true
	}
	for _, l := range fullLocks {
		if !have[l] && !have["all"] {
			out = append(out, l)
		}
	}
	return out
}
