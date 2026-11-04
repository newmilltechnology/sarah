// Package config loads .env style configuration for newmill-platform. It
// parses simple KEY=VALUE files, reports missing required keys by name, and
// builds a Config whose text output shows names only, never values.
package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

// Environment variable names held by a Config.
const (
	// EnvDBDSN holds the production database connection string.
	EnvDBDSN = "NEWMILL_DB_DSN"
	// EnvTestDBDSN holds the test database connection string.
	EnvTestDBDSN = "NEWMILL_TEST_DB_DSN"
	// EnvFieldKey holds the base64 encoded 32 byte field key.
	EnvFieldKey = "NEWMILL_FIELD_KEY"
)

// fieldKeyLen is the required decoded length of the field key in bytes.
const fieldKeyLen = 32

// Load reads the .env file at path and returns its keys and values as a map.
// Each line must be KEY=VALUE. Lines that are blank or whose first
// non-whitespace character is # are skipped. A value may be wrapped in one
// pair of surrounding double quotes, which are stripped. Values are kept
// exactly as written: no variable expansion, no escapes. Later lines
// override earlier ones for the same key. An error names the line number of
// the offending line, never its content.
func Load(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return parse(string(data))
}

// parse parses the contents of a .env file. See Load for the format.
func parse(src string) (map[string]string, error) {
	m := make(map[string]string)
	for i, line := range strings.Split(src, "\n") {
		n := i + 1
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("config: line %d: expected KEY=VALUE", n)
		}
		m[strings.TrimSpace(key)] = unquote(strings.TrimSpace(value))
	}
	return m, nil
}

// unquote strips one pair of surrounding double quotes, if both are present.
func unquote(v string) string {
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		return v[1 : len(v)-1]
	}
	return v
}

// Require returns an error naming every key in keys that is missing from m,
// and nil when all are present. The error never contains any value.
func Require(m map[string]string, keys ...string) error {
	var missing []string
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("config: missing required key(s): %s", strings.Join(missing, ", "))
}

// Config is the core configuration of the platform. Its text form is fixed
// and shows field names only: values never appear in String, GoString, or
// any fmt output, so a Config is safe to print or log.
type Config struct {
	// DBDSN is the database connection string from NEWMILL_DB_DSN.
	DBDSN string
	// TestDBDSN is the test database connection string from
	// NEWMILL_TEST_DB_DSN.
	TestDBDSN string
	// FieldKey is the 32 byte field key decoded from NEWMILL_FIELD_KEY.
	FieldKey []byte
}

// FromMap builds a Config from a map such as the one Load returns. The
// field key must decode from base64 std encoding to exactly fieldKeyLen
// bytes; any other value is an error. The error names the key and lengths,
// never the value.
func FromMap(m map[string]string) (Config, error) {
	if err := Require(m, EnvFieldKey); err != nil {
		return Config{}, err
	}
	decoded, err := base64.StdEncoding.DecodeString(m[EnvFieldKey])
	if err != nil {
		return Config{}, fmt.Errorf("config: %s must be base64 std encoding", EnvFieldKey)
	}
	if len(decoded) != fieldKeyLen {
		return Config{}, fmt.Errorf("config: %s must decode to %d bytes, got %d bytes",
			EnvFieldKey, fieldKeyLen, len(decoded))
	}
	return Config{
		DBDSN:     m[EnvDBDSN],
		TestDBDSN: m[EnvTestDBDSN],
		FieldKey:  decoded,
	}, nil
}

// redacted is the fixed placeholder printed in place of every value.
const redacted = "REDACTED"

// String returns the field names only. It is a constant: no value of a
// Config can ever reach this text.
func (c Config) String() string {
	return "Config{DBDSN=" + redacted + ", TestDBDSN=" + redacted + ", FieldKey=" + redacted + "}"
}

// GoString is String, for the %#v verb.
func (c Config) GoString() string {
	return c.String()
}

// redactedJSON returns the fixed JSON object of field names only, each set to
// REDACTED. It reads no field of a Config, so no value can reach it.
func redactedJSON() []byte {
	return []byte(`{"DBDSN":"` + redacted + `","TestDBDSN":"` + redacted + `","FieldKey":"` + redacted + `"}`)
}

// MarshalJSON returns the field names only, as a JSON object with every field
// set to REDACTED, so encoding/json can never put a Config value into JSON.
func (c Config) MarshalJSON() ([]byte, error) {
	return redactedJSON(), nil
}

// MarshalText returns the same field names only, so a Config that reaches a
// text encoder still shows names and never a value.
func (c Config) MarshalText() ([]byte, error) {
	return redactedJSON(), nil
}
