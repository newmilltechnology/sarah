package notes

import (
	"errors"
	"slices"
	"testing"
)

func TestFormatsRoundTrip(t *testing.T) {
	for _, f := range Formats() {
		keys, ok := Sections(f)
		labels, lok := Labels(f)
		if !ok || !lok || len(keys) != len(labels) {
			t.Fatalf("%s: sections %v labels %v", f, keys, labels)
		}
		in := map[string]string{}
		for _, k := range keys {
			in[k] = "  SYNTH " + k + "  "
		}
		body, err := EncodeSections(f, in)
		if err != nil {
			t.Fatalf("%s encode: %v", f, err)
		}
		out, err := DecodeSections(f, body)
		if err != nil {
			t.Fatalf("%s decode: %v", f, err)
		}
		for _, k := range keys {
			if out[k] != "SYNTH "+k {
				t.Errorf("%s %s = %q", f, k, out[k])
			}
		}
	}
	soap, _ := Sections(FormatSOAP)
	if !slices.Equal(soap, []string{"subjective", "objective", "assessment", "plan"}) {
		t.Errorf("soap = %v", soap)
	}
	body, _ := EncodeSections(FormatDAP, map[string]string{"data": "SYNTH d", "assessment": "", "plan": "SYNTH p"})
	if body != `{"data":"SYNTH d","assessment":"","plan":"SYNTH p"}` {
		t.Errorf("dap body = %s", body)
	}
}

func TestFormatsRefuse(t *testing.T) {
	for name, c := range map[string]struct {
		format string
		in     map[string]string
	}{
		"unknown format": {"progress", map[string]string{"body": "x"}},
		"missing key":    {FormatDAP, map[string]string{"data": "x", "plan": "y"}},
		"extra key":      {FormatDAP, map[string]string{"data": "x", "assessment": "y", "plan": "z", "other": "w"}},
		"wrong key":      {FormatDAP, map[string]string{"data": "x", "assessment": "y", "subjective": "z"}},
		"all empty":      {FormatBIRP, map[string]string{"behavior": " ", "intervention": "", "response": "", "plan": ""}},
		"bad utf8":       {FormatSOAP, map[string]string{"subjective": "\xff", "objective": "", "assessment": "", "plan": "x"}},
		"empty free":     {FormatFree, map[string]string{"body": "  "}},
	} {
		if _, err := EncodeSections(c.format, c.in); !errors.Is(err, ErrSections) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for name, body := range map[string]string{
		"not json":      "SYNTH plain",
		"missing key":   `{"data":"x","plan":"y"}`,
		"unknown key":   `{"data":"x","assessment":"y","plan":"z","more":"w"}`,
		"all empty":     `{"data":"","assessment":"","plan":""}`,
		"trailing data": `{"data":"x","assessment":"y","plan":"z"} {}`,
		"not strings":   `{"data":1,"assessment":"y","plan":"z"}`,
	} {
		if _, err := DecodeSections(FormatDAP, body); !errors.Is(err, ErrSections) {
			t.Errorf("decode %s: err = %v", name, err)
		}
	}
}
