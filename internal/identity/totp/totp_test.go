package totp

import (
	"errors"
	"testing"
	"time"
)

// rfc6238Vector is one row of the 8-digit test vector table in RFC 6238
// Appendix B, for the RFC's ASCII seeds: "12345678901234567890" (SHA-1),
// "12345678901234567890123456789012" (SHA-256) and
// "1234567890123456789012345678901234567890123456789012345678901234"
// (SHA-512).
type rfc6238Vector struct {
	when   int64 // seconds since the Unix epoch
	sha1   string
	sha256 string
	sha512 string
}

// Every vector in RFC 6238 Appendix B, in the RFC's order. The codes are
// quoted from the RFC table, including leading zeros.
var rfc6238Vectors = []rfc6238Vector{
	{when: 59, sha1: "94287082", sha256: "46119246", sha512: "90693936"},
	{when: 1111111109, sha1: "07081804", sha256: "68084774", sha512: "25091201"},
	{when: 1111111111, sha1: "14050471", sha256: "67062674", sha512: "99943326"},
	{when: 1234567890, sha1: "89005924", sha256: "91819424", sha512: "93441116"},
	{when: 2000000000, sha1: "69279037", sha256: "90698825", sha512: "38618901"},
	{when: 20000000000, sha1: "65353130", sha256: "77737706", sha512: "47863826"},
}

// rfc6238Seed returns the RFC's ASCII seed for an algorithm.
func rfc6238Seed(alg Algorithm) []byte {
	switch alg {
	case SHA1:
		return []byte("12345678901234567890")
	case SHA256:
		return []byte("12345678901234567890123456789012")
	case SHA512:
		return []byte("1234567890123456789012345678901234567890123456789012345678901234")
	}
	panic("test bug: unknown algorithm")
}

func (v rfc6238Vector) want(alg Algorithm) string {
	switch alg {
	case SHA1:
		return v.sha1
	case SHA256:
		return v.sha256
	case SHA512:
		return v.sha512
	}
	panic("test bug: unknown algorithm")
}

func TestRFC6238AppendixB(t *testing.T) {
	for _, alg := range []Algorithm{SHA1, SHA256, SHA512} {
		for _, v := range rfc6238Vectors {
			got, err := Generate(rfc6238Seed(alg), time.Unix(v.when, 0).UTC(), 8, alg)
			if err != nil {
				t.Fatalf("algorithm %d, T=%d: Generate: %v", alg, v.when, err)
			}
			if got != v.want(alg) {
				t.Errorf("algorithm %d, T=%d: code does not match the RFC 6238 Appendix B vector", alg, v.when)
			}
		}
	}
}

func TestValidateAcceptsCurrentStepAndOneEitherSide(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	at := time.Unix(1800000000, 0).UTC()
	code, err := Generate(secret, at, 6, SHA1)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	codeStep := at.Unix() / int64(Period/time.Second)
	for _, offset := range []int64{-1, 0, 1} {
		when := at.Add(time.Duration(offset) * Period)
		step, err := Validate(secret, code, when, 6, SHA1)
		if err != nil {
			t.Errorf("offset %d: Validate: %v", offset, err)
			continue
		}
		if step != codeStep {
			t.Errorf("offset %d: matched step is %d, want the code's own step %d", offset, step, codeStep)
		}
	}
}

func TestValidateRefusesCodeFromTwoStepsAway(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	at := time.Unix(1800000000, 0).UTC()
	code, err := Generate(secret, at, 6, SHA1)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, offset := range []int64{-2, 2} {
		when := at.Add(time.Duration(offset) * Period)
		if _, err := Validate(secret, code, when, 6, SHA1); !errors.Is(err, ErrCodeMismatch) {
			t.Errorf("offset %d: Validate = %v, want ErrCodeMismatch", offset, err)
		}
	}
}

func TestValidateRefusesWrongCode(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	other, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	at := time.Unix(1800000000, 0).UTC()
	code, err := Generate(secret, at, 6, SHA1)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, alg := range []Algorithm{SHA1, SHA256, SHA512} {
		// A code from a different secret cannot match under any algorithm.
		if _, err := Validate(other, code, at, 6, alg); !errors.Is(err, ErrCodeMismatch) {
			t.Errorf("algorithm %d: Validate = %v, want ErrCodeMismatch", alg, err)
		}
	}
}

func TestValidateRejectsBadInput(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	at := time.Unix(1800000000, 0).UTC()
	cases := []struct {
		name   string
		secret []byte
		code   string
		digits int
		alg    Algorithm
		want   error
	}{
		{"empty secret", nil, "123456", 6, SHA1, ErrInvalidSecret},
		{"too few digits", secret, "12345", 5, SHA1, ErrInvalidDigits},
		{"too many digits", secret, "123456789", 9, SHA1, ErrInvalidDigits},
		{"unknown algorithm", secret, "123456", 6, Algorithm(99), ErrInvalidAlgorithm},
	}
	for _, tc := range cases {
		if _, err := Validate(tc.secret, tc.code, at, tc.digits, tc.alg); !errors.Is(err, tc.want) {
			t.Errorf("%s: Validate = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestGenerateRejectsBadInput(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	at := time.Unix(1800000000, 0).UTC()
	if _, err := Generate(nil, at, 6, SHA1); !errors.Is(err, ErrInvalidSecret) {
		t.Errorf("Generate with empty secret = %v, want ErrInvalidSecret", err)
	}
	if _, err := Generate(secret, at, 5, SHA1); !errors.Is(err, ErrInvalidDigits) {
		t.Errorf("Generate with 5 digits = %v, want ErrInvalidDigits", err)
	}
	if _, err := Generate(secret, at, 6, Algorithm(99)); !errors.Is(err, ErrInvalidAlgorithm) {
		t.Errorf("Generate with unknown algorithm = %v, want ErrInvalidAlgorithm", err)
	}
}

func TestNewSecretIsTwentyRandomBytes(t *testing.T) {
	first, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	second, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	if len(first) != SecretBytes || len(second) != SecretBytes {
		t.Errorf("NewSecret returned secrets of %d and %d bytes, want %d", len(first), len(second), SecretBytes)
	}
	if string(first) == string(second) {
		t.Error("two NewSecret calls returned the same bytes")
	}
}

func TestGenerateAndValidateRoundTrip(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	for _, alg := range []Algorithm{SHA1, SHA256, SHA512} {
		for _, digits := range []int{6, 7, 8} {
			now := time.Now()
			code, err := Generate(secret, now, digits, alg)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if len(code) != digits {
				t.Errorf("algorithm %d, %d digits: code length %d", alg, digits, len(code))
			}
			step, err := Validate(secret, code, now, digits, alg)
			if err != nil {
				t.Errorf("algorithm %d, %d digits: Validate: %v", alg, digits, err)
				continue
			}
			if want := now.Unix() / int64(Period/time.Second); step != want {
				t.Errorf("algorithm %d, %d digits: matched step %d, want %d", alg, digits, step, want)
			}
		}
	}
}
