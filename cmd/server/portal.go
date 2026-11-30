package main

import (
	"errors"

	"newmill-platform/internal/wire/wireutil"
)

// envPortalAddr turns on the client portal: its own listener, apart from the
// staff API, so only it would face the internet once a host is chosen. Unset,
// the public pages are off; the portal's staff routes are mounted anyway (by
// its module's Data hook) and making a link answers 503 portal_off. Until a
// host is chosen it must be a 127.0.0.1 address, as the staff listener's is.
const envPortalAddr = wireutil.EnvPortalAddr

// preflightPortal checks, before anything is wired, that NEWMILL_PORTAL_ADDR,
// when set, names a 127.0.0.1 address. The listener itself is built and
// served by the portal module's Start hook, which checks the same and
// calls the modules' contributions (the video visits' TURN relay refuses
// a half-set configuration there); a refusal there stops the start too.
// In a build without the portal module the address is never used.
func preflightPortal(env map[string]string) error {
	if env[envPortalAddr] == "" {
		return nil
	}
	if err := validateAddr(env[envPortalAddr]); err != nil {
		return errors.New("portal addr host must be 127.0.0.1")
	}
	return nil
}
