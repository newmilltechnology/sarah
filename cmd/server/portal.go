//go:build !neutral

package main

import (
	"errors"

	"newmill-platform/internal/wire/videovisits"
	"newmill-platform/internal/wire/wireutil"
)

// envPortalAddr turns on the client portal: its own listener, apart from the
// staff API, so only it would face the internet once a host is chosen. Unset,
// the public pages are off; the portal's staff routes are mounted anyway (by
// its module's Data hook) and making a link answers 503 portal_off. Until a
// host is chosen it must be a 127.0.0.1 address, as the staff listener's is.
const envPortalAddr = wireutil.EnvPortalAddr

// preflightPortal checks the portal listener's start-up conditions, which
// refuse a server start as they always did: when NEWMILL_PORTAL_ADDR is set
// it must name a 127.0.0.1 address, and the TURN relay the video visits run
// on must be fully set or not at all. The listener itself is built and
// served by the portal module's Start hook, which reads the same
// configuration; a build without the portal module links neither this file
// (it is tagged !neutral) nor any portal wiring.
func preflightPortal(env map[string]string) error {
	if env[envPortalAddr] == "" {
		return nil
	}
	if err := validateAddr(env[envPortalAddr]); err != nil {
		return errors.New("portal addr host must be 127.0.0.1")
	}
	if _, err := videovisits.TurnConfig(mapEnv(env)); err != nil {
		return err
	}
	return nil
}

// mapEnv reads the server's configuration map as an Env function.
func mapEnv(m map[string]string) func(key string) string {
	return func(key string) string { return m[key] }
}
