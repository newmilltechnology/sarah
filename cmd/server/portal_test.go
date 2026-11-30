//go:build !neutral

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

// A half-configured TURN relay is refused at start-up, as before.
func TestPortalPreflightRefusesHalfTurn(t *testing.T) {
	env := map[string]string{envPortalAddr: "127.0.0.1:8444", envTurnListen: "0.0.0.0:3478"}
	if err := preflightPortal(env); err == nil {
		t.Fatal("half a relay accepted")
	}
	env[envTurnPublicIP], env[envTurnPorts] = "203.0.113.10", "49160-49200"
	if err := preflightPortal(env); err != nil {
		t.Fatalf("full relay refused: %v", err)
	}
}
