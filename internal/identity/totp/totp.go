// Package totp generates and validates time-based one-time passwords
// (TOTP) as specified in RFC 6238, over an HMAC from crypto/hmac.
//
// Codes are derived from a secret, the current 30-second time step and the
// chosen output length, using HMAC-SHA-1, HMAC-SHA-256 or HMAC-SHA-512 as
// the underlying hash. Validate accepts the current step and one step
// either side and reports which step matched, so a caller can refuse reuse
// of an already-seen code.
//
// No delivery mechanism is included: this package does not send codes
// anywhere.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"time"
)

// Period is the TOTP time step from RFC 6238: 30 seconds.
const Period = 30 * time.Second

// SecretBytes is the length in bytes of the secrets produced by NewSecret,
// matching the 160-bit HMAC-SHA-1 secret length from RFC 4226.
const SecretBytes = 20

// Algorithm names the HMAC hash used to derive a code.
type Algorithm int

// The three algorithms from RFC 6238 section 5.1.
const (
	SHA1 Algorithm = iota
	SHA256
	SHA512
)

// Errors returned by Generate, Validate and NewSecret. They never carry
// secret material.
var (
	ErrInvalidSecret    = errors.New("totp: empty secret")
	ErrInvalidAlgorithm = errors.New("totp: unknown algorithm")
	ErrInvalidDigits    = errors.New("totp: digits must be 6, 7 or 8")
	ErrCodeMismatch     = errors.New("totp: code does not match")
)

// NewSecret returns SecretBytes fresh random bytes from crypto/rand, the
// shared secret for one account. The caller stores it as it would any key.
func NewSecret() ([]byte, error) {
	secret := make([]byte, SecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("totp: reading secret: %w", err)
	}
	return secret, nil
}

// Generate returns the code for secret at time t as a decimal string of
// digits digits (6 to 8), computed with alg over the 30-second step
// containing t.
func Generate(secret []byte, t time.Time, digits int, alg Algorithm) (string, error) {
	return hotp(secret, counterAt(t), digits, alg)
}

// Validate checks code against secret at time t, accepting the step
// containing t and one step either side. The comparison is done with
// crypto/subtle, in constant time.
//
// It returns the absolute step number of the step that matched (the code's
// own step, not the validation time's step). A caller stores that number per
// account and refuses any later code whose matched step is not greater than
// the last one seen, which blocks replay of a code within the acceptance
// window.
//
// A mismatch returns ErrCodeMismatch; a bad secret, digit count or
// algorithm returns the corresponding error.
func Validate(secret []byte, code string, t time.Time, digits int, alg Algorithm) (int64, error) {
	if len(secret) == 0 {
		return 0, ErrInvalidSecret
	}
	if digits < 6 || digits > 8 {
		return 0, ErrInvalidDigits
	}
	if !alg.known() {
		return 0, ErrInvalidAlgorithm
	}
	step := counterAt(t)
	var matched int64
	ok := false
	for _, offset := range [3]int64{-1, 0, 1} {
		expected, err := hotp(secret, step+offset, digits, alg)
		if err != nil {
			return 0, err
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(expected)) == 1 {
			ok = true
			matched = step + offset
		}
	}
	if !ok {
		return 0, ErrCodeMismatch
	}
	return matched, nil
}

// counterAt returns the step number containing t.
func counterAt(t time.Time) int64 {
	return t.Unix() / int64(Period/time.Second)
}

// known reports whether alg is one of the three RFC 6238 algorithms.
func (a Algorithm) known() bool {
	switch a {
	case SHA1, SHA256, SHA512:
		return true
	}
	return false
}

// hotp returns the RFC 4226 code for the given counter, the common core of
// Generate and Validate.
func hotp(secret []byte, counter int64, digits int, alg Algorithm) (string, error) {
	if len(secret) == 0 {
		return "", ErrInvalidSecret
	}
	if digits < 6 || digits > 8 {
		return "", ErrInvalidDigits
	}
	newHash, err := alg.hash()
	if err != nil {
		return "", err
	}
	mac := hmac.New(newHash, secret)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(counter))
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := uint32(sum[offset]&0x7f)<<24 | uint32(sum[offset+1])<<16 | uint32(sum[offset+2])<<8 | uint32(sum[offset+3])
	return fmt.Sprintf("%0*d", digits, value%pow10(digits)), nil
}

// hash maps an Algorithm to its constructor from crypto/*.
func (a Algorithm) hash() (func() hash.Hash, error) {
	switch a {
	case SHA1:
		return sha1.New, nil
	case SHA256:
		return sha256.New, nil
	case SHA512:
		return sha512.New, nil
	}
	return nil, ErrInvalidAlgorithm
}

// pow10 returns 10^digits, safe because digits is capped at 8.
func pow10(digits int) uint32 {
	p := uint32(1)
	for i := 0; i < digits; i++ {
		p *= 10
	}
	return p
}
