package videovisits

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// tokenBytes is the size of a join token's random part.
const tokenBytes = 32

// TokenLen is the length of a join token's secret as text.
var TokenLen = base64.RawURLEncoding.EncodedLen(tokenBytes)

// ErrTokenRefused is the one error for every join token that is not good:
// wrong, used, expired or malformed. It never says which.
var ErrTokenRefused = errors.New("videovisits: join link refused")

// NewToken returns a new secret, 32 bytes from crypto/rand as unpadded
// base64url text, and its hash. Store the hash; hand the secret to the person
// once and never keep it.
func NewToken() (secret string, hash [32]byte, err error) {
	var b [tokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", hash, fmt.Errorf("videovisits: new token: %w", err)
	}
	secret = base64.RawURLEncoding.EncodeToString(b[:])
	return secret, HashToken(secret), nil
}

// HashToken returns the SHA-256 of secret.
func HashToken(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

// wellFormed reports whether secret could be one NewToken made.
func wellFormed(secret string) bool {
	if len(secret) != TokenLen {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	return err == nil
}

// CheckToken returns nil when secret matches t and t is neither used nor
// expired at now, and ErrTokenRefused otherwise. The hash compare is constant
// time and always runs, so a refused token takes the same work. CheckToken
// does not mark t used: the caller does that in the same transaction.
func CheckToken(t JoinToken, secret string, now time.Time) error {
	got := HashToken(secret)
	match := subtle.ConstantTimeCompare(got[:], t.Hash[:]) == 1
	if !match || !wellFormed(secret) || t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return ErrTokenRefused
	}
	return nil
}
