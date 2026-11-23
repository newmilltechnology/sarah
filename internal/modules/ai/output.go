package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// sealedOutput is what is sealed at rest: one of the three, as the action's
// output says.
type sealedOutput struct {
	Text   string            `json:"t,omitempty"`
	Choice string            `json:"c,omitempty"`
	Fields map[string]string `json:"f,omitempty"`
}

var errOutput = errors.New("ai: invalid output")

// maxRawOutput caps a backend's answer before it is parsed.
const maxRawOutput = 256 << 10

// cleanText makes model text safe to hand back: valid UTF-8, no control
// characters but newline and tab, no fence-like runs, trimmed. The window
// escapes it again and shows it as plain text.
func cleanText(s string) string { return strings.TrimSpace(neutralise(s)) }

// checkOutput holds a backend's answer to the action's shape: a text within
// MaxChars; a choice from Choices; every declared field and no other, each
// within its cap. Anything else is CodeInvalidOutput.
func checkOutput(a Action, raw string) (sealedOutput, error) {
	if len(raw) > maxRawOutput || !utf8.ValidString(raw) {
		return sealedOutput{}, errOutput
	}
	switch a.Output {
	case OutputText:
		t := cleanText(raw)
		if t == "" || utf8.RuneCountInString(t) > a.MaxChars {
			return sealedOutput{}, errOutput
		}
		return sealedOutput{Text: t}, nil
	case OutputChoice:
		var v struct {
			Choice *string `json:"choice"`
		}
		if decodeStrict(raw, &v) != nil || v.Choice == nil {
			return sealedOutput{}, errOutput
		}
		for _, c := range a.Choices {
			if c == *v.Choice {
				return sealedOutput{Choice: c}, nil
			}
		}
		return sealedOutput{}, errOutput
	case OutputFields:
		var v map[string]*string
		if decodeStrict(raw, &v) != nil || len(v) != len(a.OutFields) {
			return sealedOutput{}, errOutput
		}
		out := map[string]string{}
		for _, f := range a.OutFields {
			s, ok := v[f.Key]
			if !ok || s == nil {
				return sealedOutput{}, errOutput
			}
			t := cleanText(*s)
			if utf8.RuneCountInString(t) > f.MaxChars {
				return sealedOutput{}, errOutput
			}
			out[f.Key] = t
		}
		return sealedOutput{Fields: out}, nil
	}
	return sealedOutput{}, errOutput
}

// decodeStrict decodes exactly one JSON object, refusing unknown fields
// (for a struct), duplicate keys and trailing data.
func decodeStrict(raw string, v any) error {
	raw = strings.TrimSpace(raw)
	if dupKeys(raw) {
		return errOutput
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errOutput
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errOutput
	}
	return nil
}

// dupKeys reports whether the top-level object names a key twice.
func dupKeys(raw string) bool {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') {
		return true
	}
	seen := map[string]bool{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return true
		}
		ks, ok := k.(string)
		if !ok || seen[ks] {
			return true
		}
		seen[ks] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return true
		}
	}
	return false
}

// suggestionOf fills s's content from a sealed output.
func suggestionOf(s *Suggestion, o sealedOutput) {
	s.Text, s.Choice = o.Text, o.Choice
	if len(o.Fields) > 0 {
		s.Fields = map[string]string{}
		for k, v := range o.Fields {
			s.Fields[k] = v
		}
	}
}
