//go:build !neutral

package main

import (
	"newmill-platform/internal/modules/videovisits/turnrelay"
	"newmill-platform/internal/wire/videovisits"
	"newmill-platform/internal/wire/wireutil"
)

// The video visits' TURN relay runs only when all three are set; there are
// no defaults (the real values are a deployment decision for Nicky). The
// relay itself is the video visits module's wiring (internal/wire/
// videovisits): this is the same check, for the portal's start-up refusal,
// over the server's configuration map.
const (
	envTurnListen   = wireutil.EnvTurnListen   // UDP host:port
	envTurnPublicIP = wireutil.EnvTurnPublicIP // the address browsers reach
	envTurnPorts    = wireutil.EnvTurnPorts    // relay ports, "lo-hi"
)

// errTurnConfig names the settings, never their values.
var errTurnConfig = videovisits.ErrTurnConfig

// turnConfig reads the relay's settings: nil when none is set, an error
// when only some are or one is malformed.
func turnConfig(env map[string]string) (*turnrelay.Config, error) {
	return videovisits.TurnConfig(mapEnv(env))
}
