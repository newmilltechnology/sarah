package switches

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// MarshalJSON encodes the level as the string "full" or "lower".
func (l Level) MarshalJSON() ([]byte, error) {
	if !l.valid() {
		return nil, errors.New("switches: level must be full or lower")
	}
	return json.Marshal(l.String())
}

// UnmarshalJSON decodes the level from the string "full" or "lower". Any
// other JSON value is rejected.
func (l *Level) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return errors.New("switches: level must be the string full or lower")
	}
	switch s {
	case "full":
		*l = Full
	case "lower":
		*l = Lower
	default:
		return fmt.Errorf("switches: unknown level %q", s)
	}
	return nil
}

// UnmarshalJSON decodes a Set from a JSON object keyed by switch name.
// Unknown keys are rejected. Missing keys are filled with Full, so a partial
// object decodes to the platform defaults for the keys it omits.
func (s *Set) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var raw map[string]Level
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("switches: unexpected data after JSON object")
	}
	out := Defaults()
	for name, level := range raw {
		var ok bool
		out, ok = out.set(name, level)
		if !ok {
			return fmt.Errorf("switches: unknown switch %q", name)
		}
	}
	*s = out
	return nil
}
