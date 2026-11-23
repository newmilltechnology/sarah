package module

import (
	"testing"
	"testing/fstest"

	"newmill-platform/internal/settings"
)

func pair(v, name string) fstest.MapFS {
	return fstest.MapFS{
		v + "_" + name + ".up.sql":   {Data: []byte("SELECT 1;")},
		v + "_" + name + ".down.sql": {Data: []byte("SELECT 1;")},
	}
}

func TestCheck(t *testing.T) {
	core := pair("0001", "core")
	a := Module{Name: "alpha", Migrations: pair("1001", "alpha")}
	b := Module{Name: "beta", Requires: []string{"alpha"}, Migrations: pair("2001", "beta")}
	if err := Check(core, []Module{a, b}); err != nil {
		t.Fatalf("good build: %v", err)
	}
	if err := Check(core, nil); err != nil {
		t.Fatalf("core alone: %v", err)
	}
	for name, mods := range map[string][]Module{
		"out of order": {b, a},
		"repeated":     {a, a},
		"bad name":     {{Name: "Bad-Name"}},
		"clash":        {a, {Name: "gamma", Migrations: pair("1001", "gamma")}},
		"missing need": {b},
	} {
		if err := Check(core, mods); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if !Has([]Module{a}, "alpha") || Has([]Module{a}, "beta") {
		t.Error("Has")
	}
	s := Module{Name: "gamma", Settings: func() []settings.Def {
		return []settings.Def{{Key: "gamma.x", Label: "X", Kind: settings.Bool, Default: "true"}}
	}}
	if got := Settings([]Module{a, s}); len(got) != 1 || got[0][0].Key != "gamma.x" {
		t.Errorf("Settings = %v", got)
	}
	m, err := Migrations(core, []Module{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open("2001_beta.up.sql"); err != nil {
		t.Errorf("merged set lacks beta: %v", err)
	}
}

func TestEnvFromOnlyModuleKeys(t *testing.T) {
	env := EnvFrom(map[string]string{"NEWMILL_M_AI_ENDPOINT": "http://127.0.0.1:8080", "NEWMILL_FIELD_KEY": "SYNTH-secret", "NEWMILL_M_": "x"})
	if env("NEWMILL_M_AI_ENDPOINT") != "http://127.0.0.1:8080" {
		t.Error("a module key was not readable")
	}
	for _, k := range []string{"NEWMILL_FIELD_KEY", "NEWMILL_M_", "NEWMILL_M_ai_x", "PATH"} {
		if env(k) != "" {
			t.Errorf("%s was readable", k)
		}
	}
}
