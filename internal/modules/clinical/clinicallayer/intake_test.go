package clinicallayer

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/scheduling/schedapi"
)

// The sample intake template is synthetic and a valid forms definition.
func TestIntakeDefinition(t *testing.T) {
	d := IntakeDefinition()
	if _, err := forms.CheckDefinition(d); err != nil {
		t.Fatalf("intake definition: %v", err)
	}
	if !strings.HasPrefix(IntakeTemplateName, "SYNTH") {
		t.Fatal("template name not SYNTH")
	}
	for _, f := range d.Fields {
		if !strings.HasPrefix(f.Label, "SYNTH") {
			t.Fatalf("label of %s not SYNTH", f.Key)
		}
	}
}

// The clinic's scheduling words are a complete set the layer takes.
func TestSchedulingWords(t *testing.T) {
	if err := schedapi.NewLayer().SetWords(SchedulingWords); err != nil {
		t.Fatalf("SetWords: %v", err)
	}
}
