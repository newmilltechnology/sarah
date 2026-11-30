package main

import (
	"slices"
	"testing"
)

// A Full build locks the protective switches whatever the configuration
// says; a Lite build locks only what the configuration names.
func TestFullLocksProtectiveSwitches(t *testing.T) {
	got := lockedFor(true, "")
	for _, name := range []string{"mfa", "min_necessary", "notification_content"} {
		if !slices.Contains(got, name) {
			t.Errorf("Full build does not lock %s: %v", name, got)
		}
	}
	if got := lockedFor(true, "idle_logoff"); len(got) != 4 || got[0] != "idle_logoff" {
		t.Errorf("Full build with a configured lock = %v", got)
	}
	if got := lockedFor(true, "all"); len(got) != 1 || got[0] != "all" {
		t.Errorf("Full build with all locked = %v", got)
	}
	if got := lockedFor(true, "mfa"); len(got) != 3 {
		t.Errorf("Full build repeats a configured lock: %v", got)
	}
	if got := lockedFor(false, ""); len(got) != 0 {
		t.Errorf("Lite build locks %v", got)
	}
	if got := lockedFor(false, "mfa, retention"); len(got) != 2 {
		t.Errorf("Lite build with configured locks = %v", got)
	}
}

// The development build (no assembly tag) is every module, the clinic
// product, on the Lite core.
func TestDevelopmentAssembly(t *testing.T) {
	if len(assembly()) == 0 || assemblyProfile().Name() != "clinic" || assemblyFull() {
		t.Fatalf("development assembly: %d modules, %q, full %v", len(assembly()), assemblyProfile().Name(), assemblyFull())
	}
}
