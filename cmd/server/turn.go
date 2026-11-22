package main

import (
	"context"
	"errors"
	"net"

	"newmill-platform/internal/modules/videovisits/turnrelay"
)

// The video visits' TURN relay runs only when all three are set; there are
// no defaults (the real values are a deployment decision for Nicky).
const (
	envTurnListen   = "NEWMILL_TURN_LISTEN"    // UDP host:port
	envTurnPublicIP = "NEWMILL_TURN_PUBLIC_IP" // the address browsers reach
	envTurnPorts    = "NEWMILL_TURN_PORTS"     // relay ports, "lo-hi"
)

// errTurnConfig names the settings, never their values.
var errTurnConfig = errors.New("turn relay: NEWMILL_TURN_LISTEN, NEWMILL_TURN_PUBLIC_IP and NEWMILL_TURN_PORTS must all be set and valid, or none")

// turnConfig reads the relay's settings: nil when none is set, an error
// when only some are or one is malformed.
func turnConfig(env map[string]string) (*turnrelay.Config, error) {
	listen, ip, ports := env[envTurnListen], env[envTurnPublicIP], env[envTurnPorts]
	if listen == "" && ip == "" && ports == "" {
		return nil, nil
	}
	if listen == "" || ip == "" || ports == "" {
		return nil, errTurnConfig
	}
	lo, hi, err := turnrelay.ParsePorts(ports)
	if err != nil {
		return nil, errTurnConfig
	}
	cfg := turnrelay.Config{Listen: listen, PublicIP: net.ParseIP(ip), PortMin: lo, PortMax: hi}
	if cfg.PublicIP == nil || cfg.Validate() != nil {
		return nil, errTurnConfig
	}
	return &cfg, nil
}

// startTurn starts the relay when it is configured; it stops when ctx ends.
func startTurn(ctx context.Context, env map[string]string) (*turnrelay.Relay, error) {
	cfg, err := turnConfig(env)
	if err != nil || cfg == nil {
		return nil, err
	}
	r, err := turnrelay.Start(ctx, *cfg)
	if err != nil {
		return nil, errors.New("turn relay: could not start")
	}
	go func() {
		<-ctx.Done()
		_ = r.Close()
	}()
	return r, nil
}
