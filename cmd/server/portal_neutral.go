//go:build neutral

package main

// The neutral build carries no portal module, so it has no portal
// listener: nothing to check, and no portal code linked at all. The
// portal preflight refuses nothing, because the portal is not there.

func preflightPortal(env map[string]string) error { return nil }
