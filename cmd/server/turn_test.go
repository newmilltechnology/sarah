//go:build !neutral

package main

import (
	"errors"
	"strings"
	"testing"
)

func TestTurnConfig(t *testing.T) {
	if cfg, err := turnConfig(map[string]string{}); cfg != nil || err != nil {
		t.Fatalf("none set = %v, %v; want off", cfg, err)
	}
	good := map[string]string{envTurnListen: "0.0.0.0:3478", envTurnPublicIP: "203.0.113.10", envTurnPorts: "49160-49200"}
	cfg, err := turnConfig(good)
	if err != nil || cfg == nil || cfg.PortMin != 49160 || cfg.PortMax != 49200 {
		t.Fatalf("all set = %+v, %v", cfg, err)
	}
	for _, drop := range []string{envTurnListen, envTurnPublicIP, envTurnPorts} {
		env := map[string]string{}
		for k, v := range good {
			if k != drop {
				env[k] = v
			}
		}
		if _, err := turnConfig(env); !errors.Is(err, errTurnConfig) {
			t.Errorf("without %s: %v", drop, err)
		}
	}
	for k, bad := range map[string]string{envTurnPublicIP: "SYNTH-not-an-ip", envTurnPorts: "SYNTH-ports"} {
		env := map[string]string{}
		for kk, v := range good {
			env[kk] = v
		}
		env[k] = bad
		_, err := turnConfig(env)
		if !errors.Is(err, errTurnConfig) {
			t.Errorf("bad %s: %v", k, err)
		} else if strings.Contains(err.Error(), bad) {
			t.Errorf("error echoes the value of %s", k)
		}
	}
}
