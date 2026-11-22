package main

import (
	"context"
	"testing"

	"newmill-platform/internal/server"
)

func TestPortalListenerOffWhenUnset(t *testing.T) {
	var deps server.Deps
	srv, err := portalListener(context.Background(), map[string]string{}, nil, nil, &deps, nil)
	if err != nil || srv != nil || len(deps.Data.Modules) != 0 {
		t.Fatal("portal on without NEWMILL_PORTAL_ADDR")
	}
}

func TestPortalListenerLocalOnly(t *testing.T) {
	var deps server.Deps
	for _, addr := range []string{"0.0.0.0:8444", "192.0.2.1:8444", "localhost:8444", "8444"} {
		if _, err := portalListener(context.Background(), map[string]string{envPortalAddr: addr}, nil, nil, &deps, nil); err == nil {
			t.Fatalf("%q accepted", addr)
		}
	}
	if len(deps.Data.Modules) != 0 {
		t.Fatal("routes added for a refused address")
	}
}
