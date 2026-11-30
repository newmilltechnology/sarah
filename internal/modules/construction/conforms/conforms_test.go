package conforms

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/forms"
)

// Every sample is a valid forms definition, synthetic, and named once.
func TestSamples(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Samples() {
		if _, err := forms.CheckName(s.Name); err != nil || !strings.HasPrefix(s.Name, "SYNTH") || seen[s.Name] {
			t.Errorf("name %q", s.Name)
		}
		seen[s.Name] = true
		if _, err := forms.CheckDefinition(s.Definition); err != nil {
			t.Errorf("%s: %v", s.Name, err)
		}
		for _, f := range s.Definition.Fields {
			if !strings.HasPrefix(f.Label, "SYNTH") || (f.Kind == forms.KindInfo && !strings.HasPrefix(f.Text, "SYNTH")) {
				t.Errorf("%s: field %s not SYNTH", s.Name, f.Key)
			}
		}
		if !strings.HasPrefix(s.Definition.Statement, "SYNTH") {
			t.Errorf("%s: statement not SYNTH", s.Name)
		}
	}
	if len(seen) != 5 {
		t.Fatalf("%d samples", len(seen))
	}
}
