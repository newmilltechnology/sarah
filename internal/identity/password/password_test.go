package password

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
)

// randomPassword returns a random synthetic password for the test. It is
// never printed: failure messages name the test, not the value.
func randomPassword(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("reading random password: %v", err)
	}
	return "SYNTH-" + hex.EncodeToString(buf)
}

func TestHashVerifyRoundTrip(t *testing.T) {
	pw := randomPassword(t)
	encoded, err := Hash(pw)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	ok, err := Verify(pw, encoded)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !ok {
		t.Error("Verify rejected the password that produced the hash")
	}
}

func TestEncodedStringFormat(t *testing.T) {
	encoded, err := Hash(randomPassword(t))
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	prefix := strings.SplitN(encoded, "$", 5)
	if len(prefix) < 4 {
		t.Fatalf("encoded string has %d $-separated fields, want at least 4", len(prefix)-1)
	}
	want := "$argon2id$v=19$m=65536,t=1,p=4$"
	if !strings.HasPrefix(encoded, want) {
		t.Errorf("encoded string does not carry algorithm, version and parameters %q", want)
	}
}

func TestVerifyWrongPasswordFails(t *testing.T) {
	encoded, err := Hash(randomPassword(t))
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	ok, err := Verify(randomPassword(t), encoded)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ok {
		t.Error("Verify accepted a wrong password")
	}
}

func TestVerifyTamperedEncodedStringFails(t *testing.T) {
	pw := randomPassword(t)
	encoded, err := Hash(pw)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}

	// Change one character in the middle of the derived key. A middle
	// character carries six full bits of the key; the last one carries
	// padding bits too, so changing it can decode to the same key.
	parts := strings.Split(encoded, "$")
	ok, err := Verify(pw, strings.Join(append(parts[:5:5], flipMiddle(parts[5])), "$"))
	if err != nil {
		t.Fatalf("Verify tampered key: %v", err)
	}
	if ok {
		t.Error("Verify accepted a tampered encoded string")
	}

	// Change one character in the middle of the salt: must not match either.
	ok, err = Verify(pw, strings.Join([]string{parts[0], parts[1], parts[2], parts[3], flipMiddle(parts[4]), parts[5]}, "$"))
	if err != nil {
		t.Fatalf("Verify tampered salt: %v", err)
	}
	if ok {
		t.Error("Verify accepted an encoded string with a tampered salt")
	}
}

// flipMiddle returns s with its middle character changed to a different
// base64 character.
func flipMiddle(s string) string {
	b := []byte(s)
	i := len(b) / 2
	if b[i] == 'A' {
		b[i] = 'B'
	} else {
		b[i] = 'A'
	}
	return string(b)
}

func TestVerifyRejectsMalformedEncodedStrings(t *testing.T) {
	encoded, err := Hash(randomPassword(t))
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	wrongAlgorithm := strings.Replace(encoded, algorithmID, "argon2i", 1)
	wrongVersion := strings.Replace(encoded, "v=19", "v=16", 1)
	cases := map[string]string{
		"empty":            "",
		"no delimiters":    "argon2id v=19 m=65536,t=1,p=4 salt key",
		"short":            "$argon2id$v=19$m=65536,t=1,p=4$c2FsdA$c",
		"missing fields":   "$argon2id$v=19$m=65536,t=1,p=4",
		"extra field":      encoded + "$extra",
		"algorithm":        wrongAlgorithm,
		"version":          wrongVersion,
		"garbage":          "not a phc string at all",
		"zero threads":     strings.Replace(encoded, "p=4", "p=0", 1),
		"wrapped threads":  strings.Replace(encoded, "p=4", "p=260", 1),
		"reordered params": strings.Replace(encoded, "m=65536,t=1,p=4", "t=1,m=65536,p=4", 1),
		"unknown param":    strings.Replace(encoded, "p=4", "x=4", 1),
	}
	for name, tc := range cases {
		ok, err := Verify(randomPassword(t), tc)
		if err == nil {
			t.Errorf("%s: Verify returned no error, want a rejection", name)
		}
		if ok {
			t.Errorf("%s: Verify accepted a malformed encoded string", name)
		}
	}
}

func TestTwoHashesOfOnePasswordDiffer(t *testing.T) {
	pw := randomPassword(t)
	first, err := Hash(pw)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	second, err := Hash(pw)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if first == second {
		t.Error("two hashes of one password are identical, want a fresh salt each call")
	}
	for i, h := range []string{first, second} {
		ok, err := Verify(pw, h)
		if err != nil {
			t.Fatalf("Verify hash %d: %v", i, err)
		}
		if !ok {
			t.Errorf("Verify hash %d: rejected the correct password", i)
		}
	}
}
