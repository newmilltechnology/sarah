package main

import (
	"testing"
)

func TestPortalListenerOffWhenUnset(t *testing.T) {
	if err := preflightPortal(map[string]string{}); err != nil {
		t.Fatalf("portal on without NEWMILL_PORTAL_ADDR: %v", err)
	}
}

func TestPortalListenerLocalOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8444", "192.0.2.1:8444", "localhost:8444", "8444"} {
		if err := preflightPortal(map[string]string{envPortalAddr: addr}); err == nil {
			t.Fatalf("%q accepted", addr)
		}
	}
	if err := preflightPortal(map[string]string{envPortalAddr: "127.0.0.1:8444"}); err != nil {
		t.Fatalf("local address refused: %v", err)
	}
}
