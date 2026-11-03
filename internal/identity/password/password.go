// Package password hashes and verifies passwords with Argon2id.
//
// Hash produces an encoded string in the PHC string format holding the
// algorithm, version, parameters, salt and key, so hashed passwords can be
// stored directly and re-verified later even if the parameters change.
// Verify compares in constant time and rejects anything it cannot parse or
// whose algorithm is not argon2id.
//
// This package does not touch a database and does not log.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	// algorithmID is the PHC algorithm identifier for Argon2id.
	algorithmID = "argon2id"

	// version is the Argon2 version (0x13), the only version implemented by
	// golang.org/x/crypto/argon2, so it is the only version Verify accepts.
	version = 19
)

// Params are the Argon2id cost parameters and the salt and key lengths.
//
// The values set in DefaultParams follow the recommendation in the
// golang.org/x/crypto/argon2 package documentation for IDKey, which says to
// use memory = 64*1024 KiB, time = 1, threads = 4 and keyLen = 32 for
// password hashing. The salt length is 16 bytes, the length recommended in
// RFC 9106 section 4.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32 // passes over memory
	Threads uint8  // parallelism
	KeyLen  uint32 // bytes of derived key
	SaltLen uint32 // bytes of random salt
}

// DefaultParams is the single place where the hashing parameters are set.
// Every hash produced by this package uses it; Verify instead uses the
// parameters embedded in the encoded string it is given.
var DefaultParams = Params{
	Memory:  64 * 1024,
	Time:    1,
	Threads: 4,
	KeyLen:  32,
	SaltLen: 16,
}

// Errors returned by Hash and Verify. Never carry password material.
var (
	ErrInvalidHash    = errors.New("password: invalid encoded hash")
	ErrWrongAlgorithm = errors.New("password: encoded hash is not argon2id")
)

// Hash hashes password using DefaultParams and returns an encoded string in
// the PHC string format:
//
//	$argon2id$v=19$m=<memory>,t=<time>,p=<threads>$<salt>$<key>
//
// with the salt and key base64-encoded without padding. The salt is SaltLen
// fresh random bytes from crypto/rand on every call, so two calls with the
// same password return different strings.
func Hash(password string) (string, error) {
	salt := make([]byte, DefaultParams.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: reading salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, DefaultParams.Time, DefaultParams.Memory, DefaultParams.Threads, DefaultParams.KeyLen)
	return encode(DefaultParams, salt, key), nil
}

// Verify reports whether password matches encoded, an encoded string
// produced by Hash. It rejects any encoded string it cannot parse or whose
// algorithm is not argon2id with a non-nil error. The comparison is done
// with crypto/subtle, in constant time.
func Verify(password, encoded string) (bool, error) {
	p, salt, want, err := decode(encoded)
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, nil
	}
	return true, nil
}

// encode renders the PHC string for the given parameters, salt and key.
func encode(p Params, salt, key []byte) string {
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		algorithmID, version, p.Memory, p.Time, p.Threads,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

// decode parses an encoded PHC string into its parameters, salt and key. It
// rejects anything that is not a well-formed argon2id string of version 19.
func decode(encoded string) (Params, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	// "", algorithm, version, parameters, salt, key
	if len(parts) != 6 || parts[0] != "" {
		return Params{}, nil, nil, ErrInvalidHash
	}
	if parts[1] != algorithmID {
		return Params{}, nil, nil, ErrWrongAlgorithm
	}
	if parts[2] != fmt.Sprintf("v=%d", version) {
		return Params{}, nil, nil, ErrInvalidHash
	}
	p, err := parseParams(parts[3])
	if err != nil {
		return Params{}, nil, nil, err
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return Params{}, nil, nil, ErrInvalidHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil {
		return Params{}, nil, nil, ErrInvalidHash
	}
	if len(salt) < 8 || len(key) < 4 {
		return Params{}, nil, nil, ErrInvalidHash
	}
	return p, salt, key, nil
}

// parseParams parses the "m=<memory>,t=<time>,p=<threads>" field.
func parseParams(field string) (Params, error) {
	fields := strings.Split(field, ",")
	if len(fields) != 3 {
		return Params{}, ErrInvalidHash
	}
	// The three fields must appear exactly as m, t, p, in that order. p is
	// parsed as 8 bits, the width argon2.IDKey takes, so a value that would
	// wrap (such as 256) is refused rather than truncated.
	var vals [3]uint64
	for i, want := range [3]string{"m=", "t=", "p="} {
		if !strings.HasPrefix(fields[i], want) {
			return Params{}, ErrInvalidHash
		}
		bits := 32
		if want == "p=" {
			bits = 8
		}
		v, err := strconv.ParseUint(fields[i][len(want):], 10, bits)
		if err != nil {
			return Params{}, ErrInvalidHash
		}
		vals[i] = v
	}
	p := Params{
		Memory:  uint32(vals[0]),
		Time:    uint32(vals[1]),
		Threads: uint8(vals[2]),
	}
	// Refuse parameters the algorithm cannot run with (argon2.IDKey panics
	// when threads is 0), or that are large enough to be used as a
	// denial-of-service vector against Verify.
	if p.Time < 1 || p.Threads < 1 || p.Memory < 8*uint32(p.Threads) || p.Memory > 4*1024*1024 {
		return Params{}, ErrInvalidHash
	}
	return p, nil
}
