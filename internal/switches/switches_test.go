package switches

import (
	"encoding/json"
	"reflect"
	"testing"
)

func loweredSet(name string) Set {
	s, ok := Defaults().set(name, Lower)
	if !ok {
		panic("test bug: unknown switch " + name)
	}
	return s
}

func TestDefaultsIsEverySwitchFull(t *testing.T) {
	got := Defaults()
	if got != (Set{}) {
		t.Fatalf("Defaults() = %+v, want the zero Set", got)
	}
	for _, name := range SwitchNames() {
		if lvl, ok := got.level(name); !ok || lvl != Full {
			t.Errorf("%s = %v, want full", name, lvl)
		}
	}
}

func TestLowerRefusedOnCoveredTenant(t *testing.T) {
	for _, name := range SwitchNames() {
		tenant := Tenant{ID: "SYNTH-TENANT-0001", HIPAACovered: true, Switches: Defaults()}
		got, d := Change(tenant, name, Lower)
		if d.Allowed {
			t.Errorf("%s: lowering on a covered tenant was allowed, want refused", name)
		}
		if d.AuditAction != AuditSwitchLowerRefused {
			t.Errorf("%s: AuditAction = %q, want %q", name, d.AuditAction, AuditSwitchLowerRefused)
		}
		if d.Reason != ReasonLowerRefusedOnCovered {
			t.Errorf("%s: Reason = %q, want %q", name, d.Reason, ReasonLowerRefusedOnCovered)
		}
		if !reflect.DeepEqual(got, tenant) {
			t.Errorf("%s: tenant changed on a refused change", name)
		}
		if lvl, _ := got.Switches.level(name); lvl != Full {
			t.Errorf("%s: level = %v after refusal, want full", name, lvl)
		}
	}
}

func TestLowerAllowedOnNonCoveredTenant(t *testing.T) {
	for _, name := range SwitchNames() {
		tenant := Tenant{ID: "SYNTH-TENANT-0002", HIPAACovered: false, Switches: Defaults()}
		got, d := Change(tenant, name, Lower)
		if !d.Allowed {
			t.Errorf("%s: lowering on a non-covered tenant was refused, want allowed", name)
		}
		if d.AuditAction != AuditSwitchLower {
			t.Errorf("%s: AuditAction = %q, want %q", name, d.AuditAction, AuditSwitchLower)
		}
		if want := loweredSet(name); !reflect.DeepEqual(got.Switches, want) {
			t.Errorf("%s: switches = %+v, want %+v", name, got.Switches, want)
		}
		if got.ID != tenant.ID || got.HIPAACovered != tenant.HIPAACovered {
			t.Errorf("%s: ID or HIPAACovered changed", name)
		}
	}
}

func TestRaiseWorksOnCoveredAndNonCoveredTenant(t *testing.T) {
	for _, covered := range []bool{false, true} {
		for _, name := range SwitchNames() {
			tenant := Tenant{ID: "SYNTH-TENANT-0003", HIPAACovered: covered, Switches: loweredSet(name)}
			got, d := Change(tenant, name, Full)
			if !d.Allowed {
				t.Errorf("%s (covered=%v): raising was refused, want allowed", name, covered)
			}
			if d.AuditAction != AuditSwitchRaise {
				t.Errorf("%s (covered=%v): AuditAction = %q, want %q", name, covered, d.AuditAction, AuditSwitchRaise)
			}
			if lvl, _ := got.Switches.level(name); lvl != Full {
				t.Errorf("%s (covered=%v): level = %v, want full", name, covered, lvl)
			}
		}
	}
}

func TestUnknownSwitchNameRefused(t *testing.T) {
	tenant := Tenant{ID: "SYNTH-TENANT-0004", HIPAACovered: false, Switches: Defaults()}
	for _, name := range []string{"", " ", "mfa ", "MFA", "mfa2", "notifications", "switches", "bogus"} {
		for _, level := range []Level{Full, Lower} {
			got, d := Change(tenant, name, level)
			if d.Allowed {
				t.Errorf("%q: unknown switch name allowed, want refused", name)
			}
			if d.AuditAction != AuditSwitchUnknownRefused {
				t.Errorf("%q: AuditAction = %q, want %q", name, d.AuditAction, AuditSwitchUnknownRefused)
			}
			if d.Reason != ReasonUnknownSwitch {
				t.Errorf("%q: Reason = %q, want %q", name, d.Reason, ReasonUnknownSwitch)
			}
			if !reflect.DeepEqual(got, tenant) {
				t.Errorf("%q: tenant changed on a refused change", name)
			}
		}
	}
}

func TestInvalidLevelRefused(t *testing.T) {
	tenant := Tenant{ID: "SYNTH-TENANT-0005", HIPAACovered: true, Switches: Defaults()}
	got, d := Change(tenant, SwitchMFA, Level(42))
	if d.Allowed {
		t.Error("invalid level allowed, want refused")
	}
	if d.AuditAction != AuditSwitchUnknownRefused {
		t.Errorf("AuditAction = %q, want %q", d.AuditAction, AuditSwitchUnknownRefused)
	}
	if d.Reason != ReasonInvalidLevel {
		t.Errorf("Reason = %q, want %q", d.Reason, ReasonInvalidLevel)
	}
	if !reflect.DeepEqual(got, tenant) {
		t.Error("tenant changed on a refused change")
	}
}

func TestHIPAACoveredCannotGoFromTrueToFalse(t *testing.T) {
	tenant := Tenant{ID: "SYNTH-TENANT-0006", HIPAACovered: true, Switches: Defaults()}
	got, d := SetHIPAACovered(tenant, false)
	if d.Allowed {
		t.Error("hipaa_covered true to false allowed, want refused")
	}
	if d.AuditAction != AuditHIPAACoveredLowerRefused {
		t.Errorf("AuditAction = %q, want %q", d.AuditAction, AuditHIPAACoveredLowerRefused)
	}
	if d.Reason != ReasonHIPAACoveredLowerRefused {
		t.Errorf("Reason = %q, want %q", d.Reason, ReasonHIPAACoveredLowerRefused)
	}
	if !reflect.DeepEqual(got, tenant) {
		t.Error("tenant changed on a refused change")
	}
}

func TestHIPAACoveredCanBeRaised(t *testing.T) {
	tenant := Tenant{ID: "SYNTH-TENANT-0007", HIPAACovered: false, Switches: loweredSet(SwitchMFA)}
	got, d := SetHIPAACovered(tenant, true)
	if !d.Allowed {
		t.Errorf("hipaa_covered false to true refused, want allowed: %s", d.Reason)
	}
	if d.AuditAction != AuditSwitchRaise {
		t.Errorf("AuditAction = %q, want %q", d.AuditAction, AuditSwitchRaise)
	}
	if !got.HIPAACovered {
		t.Error("HIPAACovered still false after allowed raise")
	}
	if got.Switches != tenant.Switches {
		t.Error("switches changed when raising hipaa_covered")
	}
}

func TestSetHIPAACoveredNoChangeAllowed(t *testing.T) {
	for _, covered := range []bool{false, true} {
		tenant := Tenant{ID: "SYNTH-TENANT-0008", HIPAACovered: covered, Switches: Defaults()}
		got, d := SetHIPAACovered(tenant, covered)
		if !d.Allowed || d.Reason != ReasonNoChange {
			t.Errorf("covered=%v: no-change request allowed=%v reason=%q, want allowed with %q", covered, d.Allowed, d.Reason, ReasonNoChange)
		}
		if !reflect.DeepEqual(got, tenant) {
			t.Errorf("covered=%v: tenant changed on a no-change request", covered)
		}
	}
}

func TestSetJSONRoundTripKeepsAllKeys(t *testing.T) {
	want := Defaults()
	want, _ = want.set(SwitchRetention, Lower)
	want, _ = want.set(SwitchIdleLogoff, Lower)
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatalf("marshal produced invalid JSON: %v", err)
	}
	if len(keys) != len(SwitchNames()) {
		t.Errorf("marshaled %d keys, want %d: %s", len(keys), len(SwitchNames()), data)
	}
	for _, name := range SwitchNames() {
		if _, ok := keys[name]; !ok {
			t.Errorf("marshaled JSON missing key %q: %s", name, data)
		}
	}
	var got Set
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got != want {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

func TestSetJSONMissingKeyFillsFull(t *testing.T) {
	for _, name := range SwitchNames() {
		data := `{"` + name + `":"lower"}`
		var got Set
		if err := json.Unmarshal([]byte(data), &got); err != nil {
			t.Fatalf("%s: unmarshal: %v", data, err)
		}
		for _, other := range SwitchNames() {
			lvl, _ := got.level(other)
			want := Full
			if other == name {
				want = Lower
			}
			if lvl != want {
				t.Errorf("%s: %s = %v, want %v", data, other, lvl, want)
			}
		}
	}
}

func TestSetJSONEmptyObjectIsAllFull(t *testing.T) {
	var got Set
	if err := json.Unmarshal([]byte("{}"), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got != Defaults() {
		t.Errorf("{} decoded to %+v, want all Full", got)
	}
}

func TestSetJSONUnknownKeyRejected(t *testing.T) {
	for _, data := range []string{
		`{"mfa":"full","mfa_legacy":"full"}`,
		`{"idle":"lower"}`,
		`{"notification_content":"lower","bogus":"full"}`,
	} {
		var got Set
		if err := json.Unmarshal([]byte(data), &got); err == nil {
			t.Errorf("%s: unknown key accepted, want rejected", data)
		}
	}
}

func TestSetJSONInvalidValuesRejected(t *testing.T) {
	for _, data := range []string{
		`{"mfa":"banana"}`,
		`{"mfa":1}`,
		`{"mfa":null}`,
		`[{"mfa":"full"}]`,
		`{"mfa":"full"} {"idle_logoff":"lower"}`,
		`{"mfa":"full"} trailing`,
	} {
		var got Set
		if err := json.Unmarshal([]byte(data), &got); err == nil {
			t.Errorf("%s: invalid JSON accepted, want rejected", data)
		}
	}
}

func TestLevelMarshalInvalidRejected(t *testing.T) {
	if _, err := json.Marshal(Level(9)); err == nil {
		t.Error("marshal of invalid level succeeded, want error")
	}
}
