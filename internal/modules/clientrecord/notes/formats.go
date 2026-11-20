package notes

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// Note formats. Free text is the body itself; the structured formats keep
// their sections as a JSON object, sealed as one body like free text.
const (
	FormatFree = "free"
	FormatSOAP = "soap"
	FormatDAP  = "dap"
	FormatBIRP = "birp"
)

// ErrSections is returned for sections that do not fit their format. Its
// text carries no input.
var ErrSections = errors.New("notes: sections do not fit the format")

type section struct{ key, label string }

var formats = map[string][]section{
	FormatFree: {{"body", "Note"}},
	FormatSOAP: {{"subjective", "Subjective"}, {"objective", "Objective"}, {"assessment", "Assessment"}, {"plan", "Plan"}},
	FormatDAP:  {{"data", "Data"}, {"assessment", "Assessment"}, {"plan", "Plan"}},
	FormatBIRP: {{"behavior", "Behavior"}, {"intervention", "Intervention"}, {"response", "Response"}, {"plan", "Plan"}},
}

// Formats lists every format, in the order a screen offers them.
func Formats() []string { return []string{FormatFree, FormatSOAP, FormatDAP, FormatBIRP} }

// Sections returns the section keys of format, in order.
func Sections(format string) ([]string, bool) {
	f, ok := formats[format]
	if !ok {
		return nil, false
	}
	out := make([]string, len(f))
	for i, s := range f {
		out[i] = s.key
	}
	return out, true
}

// Labels returns the display label of each section of format, in order.
func Labels(format string) ([]string, bool) {
	f, ok := formats[format]
	if !ok {
		return nil, false
	}
	out := make([]string, len(f))
	for i, s := range f {
		out[i] = s.label
	}
	return out, true
}

// EncodeSections returns the body for a structured note: a JSON object with
// exactly the format's keys, in order, each value trimmed. Every key must be
// given and at least one value must be non-empty. For free text it returns
// the "body" section trimmed.
func EncodeSections(format string, sections map[string]string) (string, error) {
	f, ok := formats[format]
	if !ok || len(sections) != len(f) {
		return "", ErrSections
	}
	if format == FormatFree {
		b, ok := sections["body"]
		b = strings.TrimSpace(b)
		if !ok || b == "" || !utf8.ValidString(b) {
			return "", ErrSections
		}
		return b, nil
	}
	var buf strings.Builder
	buf.WriteByte('{')
	filled := false
	for i, s := range f {
		v, ok := sections[s.key]
		if !ok || !utf8.ValidString(v) {
			return "", ErrSections
		}
		v = strings.TrimSpace(v)
		filled = filled || v != ""
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(s.key)
		val, _ := json.Marshal(v)
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(val)
	}
	buf.WriteByte('}')
	if !filled {
		return "", ErrSections
	}
	return buf.String(), nil
}

// DecodeSections reverses EncodeSections.
func DecodeSections(format, body string) (map[string]string, error) {
	f, ok := formats[format]
	if !ok {
		return nil, ErrSections
	}
	if format == FormatFree {
		return map[string]string{"body": body}, nil
	}
	var m map[string]string
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || dec.More() {
		return nil, ErrSections
	}
	if len(m) != len(f) {
		return nil, ErrSections
	}
	filled := false
	for _, s := range f {
		v, ok := m[s.key]
		if !ok {
			return nil, ErrSections
		}
		filled = filled || strings.TrimSpace(v) != ""
	}
	if !filled {
		return nil, ErrSections
	}
	return m, nil
}
