package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// synthHex returns n random bytes as hex. Tests generate their own values.
func synthHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("reading random bytes: %v", err)
	}
	return hex.EncodeToString(b)
}

// writeEnvFile writes content to a .env file inside t.TempDir and returns
// its path.
func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing test file: %v", err)
	}
	return path
}

func TestLoadParsesCommentsBlanksAndQuotes(t *testing.T) {
	path := writeEnvFile(t, `# a full comment line
   # an indented comment

ALPHA=one
BETA = spaced value
QUOTED="hello world"
EMPTY=
TAILQUOTES="trailing spaces kept inside"   
HASH=a#b inside
DOLLAR=$HOME and ${OTHER} stay literal
`)
	m, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := map[string]string{
		"ALPHA":      "one",
		"BETA":       "spaced value",
		"QUOTED":     "hello world",
		"EMPTY":      "",
		"TAILQUOTES": "trailing spaces kept inside",
		"HASH":       "a#b inside",
		"DOLLAR":     "$HOME and ${OTHER} stay literal",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("key %s = %q, want %q", k, m[k], v)
		}
	}
	if len(m) != len(want) {
		t.Errorf("Load returned %d keys, want %d", len(m), len(want))
	}
}

func TestLoadNoVariableExpansion(t *testing.T) {
	path := writeEnvFile(t, "KEY=${OTHER}\nOTHER=$KEY\n")
	m, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m["KEY"] != "${OTHER}" || m["OTHER"] != "$KEY" {
		t.Errorf("values were expanded: KEY=%q OTHER=%q", m["KEY"], m["OTHER"])
	}
}

func TestLoadHandlesCRLF(t *testing.T) {
	path := writeEnvFile(t, "# comment\r\nKEY=value\r\n\r\nOTHER=2\r\n")
	m, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m["KEY"] != "value" || m["OTHER"] != "2" {
		t.Errorf("CRLF handling wrong: KEY=%q OTHER=%q", m["KEY"], m["OTHER"])
	}
}

func TestLoadErrorNamesLineNotContent(t *testing.T) {
	secret := "SYNTH-" + synthHex(t, 16)
	path := writeEnvFile(t, "GOOD=1\nno equals sign here "+secret+"\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "line 2") {
		t.Errorf("error %q does not name line 2", msg)
	}
	if strings.Contains(msg, secret) || strings.Contains(msg, "no equals") {
		t.Errorf("error %q leaks line content", msg)
	}
}

func TestLoadEmptyKeyIsError(t *testing.T) {
	path := writeEnvFile(t, "GOOD=1\n=novalue\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "line 2") {
		t.Errorf("error %q does not name line 2", err.Error())
	}
}

func TestLoadMissingFileIsError(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "absent.env")); err == nil {
		t.Fatal("Load of a missing file succeeded, want an error")
	}
}

func TestRequireListsMissingNames(t *testing.T) {
	m := map[string]string{"A": "1", "B": "2"}
	if err := Require(m, "A"); err != nil {
		t.Errorf("Require with all keys present: %v", err)
	}
	err := Require(m, "A", "C", "D")
	if err == nil {
		t.Fatal("Require with missing keys returned nil")
	}
	msg := err.Error()
	for _, want := range []string{"C", "D"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not name missing key %s", msg, want)
		}
	}
	if strings.Contains(msg, "1") && strings.Contains(msg, "A") {
		t.Errorf("error %q may leak values", msg)
	}
}

// validFieldKey returns a base64 std encoding of 32 random bytes.
func validFieldKey(t *testing.T) (raw string, decoded []byte) {
	t.Helper()
	decoded = make([]byte, 32)
	if _, err := rand.Read(decoded); err != nil {
		t.Fatalf("reading random bytes: %v", err)
	}
	return base64.StdEncoding.EncodeToString(decoded), decoded
}

func TestFromMapAcceptsValidFieldKey(t *testing.T) {
	raw, decoded := validFieldKey(t)
	cfg, err := FromMap(map[string]string{
		EnvDBDSN:     "SYNTH-dsn-" + synthHex(t, 8),
		EnvTestDBDSN: "SYNTH-testdsn-" + synthHex(t, 8),
		EnvFieldKey:  raw,
	})
	if err != nil {
		t.Fatalf("FromMap: %v", err)
	}
	if string(cfg.FieldKey) != string(decoded) {
		t.Error("FieldKey is not the decoded value")
	}
	if len(cfg.FieldKey) != fieldKeyLen {
		t.Errorf("FieldKey is %d bytes, want %d", len(cfg.FieldKey), fieldKeyLen)
	}
}

func TestFromMapRejectsBadFieldKeys(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]string
	}{
		{"missing key", map[string]string{}},
		{"not base64", map[string]string{EnvFieldKey: "not base64 @ all!"}},
		{"short", map[string]string{EnvFieldKey: base64.StdEncoding.EncodeToString(make([]byte, 16))}},
		{"31 bytes", map[string]string{EnvFieldKey: base64.StdEncoding.EncodeToString(make([]byte, 31))}},
		{"33 bytes", map[string]string{EnvFieldKey: base64.StdEncoding.EncodeToString(make([]byte, 33))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := FromMap(tc.m)
			if err == nil {
				t.Fatal("FromMap succeeded, want an error")
			}
			if cfg.FieldKey != nil {
				t.Error("error result carries a FieldKey")
			}
			if !strings.Contains(err.Error(), EnvFieldKey) {
				t.Errorf("error %q does not name %s", err.Error(), EnvFieldKey)
			}
			if raw := tc.m[EnvFieldKey]; raw != "" && strings.Contains(err.Error(), raw) {
				t.Errorf("error %q leaks the key value", err.Error())
			}
		})
	}
}

func TestConfigTextShowsNamesOnly(t *testing.T) {
	dsn := "SYNTH-postgres://user:" + synthHex(t, 16) + "@host/db"
	testDSN := "SYNTH-postgres://user:" + synthHex(t, 16) + "@host/testdb"
	raw, decoded := validFieldKey(t)
	cfg := Config{DBDSN: dsn, TestDBDSN: testDSN, FieldKey: decoded}
	decodedHex := hex.EncodeToString(decoded)
	decodedB64 := base64.StdEncoding.EncodeToString(decoded)

	want := "Config{DBDSN=" + redacted + ", TestDBDSN=" + redacted + ", FieldKey=" + redacted + "}"
	got := []struct {
		label string
		text  string
	}{
		{"String", cfg.String()},
		{"GoString", cfg.GoString()},
		{"%v", fmt.Sprintf("%v", cfg)},
		{"%+v", fmt.Sprintf("%+v", cfg)},
		{"%v pointer", fmt.Sprintf("%v", &cfg)},
		{"%+v pointer", fmt.Sprintf("%+v", &cfg)},
		{"%#v", fmt.Sprintf("%#v", cfg)},
	}
	for _, g := range got {
		if g.text != want {
			t.Errorf("%s = %q, want %q", g.label, g.text, want)
		}
		for _, name := range []string{"DBDSN", "TestDBDSN", "FieldKey"} {
			if !strings.Contains(g.text, name) {
				t.Errorf("%s output %q does not show name %s", g.label, g.text, name)
			}
		}
		for _, secret := range []string{dsn, testDSN, raw, decodedHex, decodedB64} {
			if strings.Contains(g.text, secret) {
				t.Errorf("%s output %q leaks a value", g.label, g.text)
			}
		}
	}
}

func TestConfigJSONNeverShowsValues(t *testing.T) {
	dsn := "SYNTH-postgres://user:" + synthHex(t, 16) + "@host/db"
	testDSN := "SYNTH-postgres://user:" + synthHex(t, 16) + "@host/testdb"
	raw, decoded := validFieldKey(t)
	cfg := Config{DBDSN: dsn, TestDBDSN: testDSN, FieldKey: decoded}
	secrets := []string{
		dsn, testDSN, raw,
		hex.EncodeToString(decoded),
		base64.StdEncoding.EncodeToString(decoded),
	}

	valueJSON, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(Config): %v", err)
	}
	pointerJSON, err := json.Marshal(&cfg)
	if err != nil {
		t.Fatalf("json.Marshal(*Config): %v", err)
	}
	text, err := cfg.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText: %v", err)
	}

	got := []struct {
		label string
		text  string
	}{
		{"json.Marshal", string(valueJSON)},
		{"json.Marshal pointer", string(pointerJSON)},
		{"MarshalText", string(text)},
		{"%v", fmt.Sprintf("%v", cfg)},
		{"%+v", fmt.Sprintf("%+v", cfg)},
		{"%v pointer", fmt.Sprintf("%v", &cfg)},
		{"%+v pointer", fmt.Sprintf("%+v", &cfg)},
		{"%#v", fmt.Sprintf("%#v", cfg)},
	}
	for _, g := range got {
		for _, secret := range secrets {
			if strings.Contains(g.text, secret) {
				t.Errorf("%s output %q leaks a value", g.label, g.text)
			}
		}
	}

	// The JSON form is an object of the field names, each REDACTED.
	for _, src := range []string{string(valueJSON), string(pointerJSON), string(text)} {
		fields := make(map[string]string)
		if err := json.Unmarshal([]byte(src), &fields); err != nil {
			t.Fatalf("output %q is not a JSON object: %v", src, err)
		}
		if len(fields) != 3 {
			t.Errorf("output %q has %d fields, want 3", src, len(fields))
		}
		for _, name := range []string{"DBDSN", "TestDBDSN", "FieldKey"} {
			if fields[name] != redacted {
				t.Errorf("output %q has %s = %q, want %q", src, name, fields[name], redacted)
			}
		}
	}
}
