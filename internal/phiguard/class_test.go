package phiguard

import "testing"

func TestClassString(t *testing.T) {
	tests := map[Class]string{
		P0: "P0",
		P1: "P1",
		P2: "P2",
		P3: "P3",
	}
	for c, want := range tests {
		if got := c.String(); got != want {
			t.Errorf("Class(%d).String() = %q, want %q", int(c), got, want)
		}
	}
	if got := Class(42).String(); got != "Class(42)" {
		t.Errorf("Class(42).String() = %q, want %q", got, "Class(42)")
	}
}

func TestRegisterAndClassOf(t *testing.T) {
	Register("SYNTH_patient_name", P1)
	Register("SYNTH_diagnosis", P2)
	Register("SYNTH_psychotherapy_note", P3)

	if c, ok := ClassOf("SYNTH_patient_name"); !ok || c != P1 {
		t.Errorf("ClassOf(%q) = %v, %v; want P1, true", "SYNTH_patient_name", c, ok)
	}
	if c, ok := ClassOf("SYNTH_diagnosis"); !ok || c != P2 {
		t.Errorf("ClassOf(%q) = %v, %v; want P2, true", "SYNTH_diagnosis", c, ok)
	}
	if c, ok := ClassOf("SYNTH_psychotherapy_note"); !ok || c != P3 {
		t.Errorf("ClassOf(%q) = %v, %v; want P3, true", "SYNTH_psychotherapy_note", c, ok)
	}
	if _, ok := ClassOf("SYNTH_field_nobody_registered"); ok {
		t.Error("ClassOf reported an unregistered field as registered")
	}
}

func TestMustClassUnknownFieldIsP3(t *testing.T) {
	if got := MustClass("SYNTH_field_nobody_registered"); got != P3 {
		t.Errorf("MustClass on an unknown field = %v, want P3", got)
	}
}

func TestMustClassRegisteredField(t *testing.T) {
	Register("SYNTH_tenant_id", P0)
	if got := MustClass("SYNTH_tenant_id"); got != P0 {
		t.Errorf("MustClass(%q) = %v, want P0", "SYNTH_tenant_id", got)
	}
}

func TestClassOfUnknownFieldIsP3AndFalse(t *testing.T) {
	c, ok := ClassOf("SYNTH_field_nobody_registered")
	if ok {
		t.Error("ClassOf reported an unregistered field as registered")
	}
	if c != P3 {
		t.Errorf("ClassOf on an unknown field = %v, want P3", c)
	}
}
