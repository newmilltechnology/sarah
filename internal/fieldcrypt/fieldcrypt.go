// Package fieldcrypt seals and opens individual stored field values with
// AES-256-GCM. A sealed value is one version byte 0x01, a fresh 12 byte
// nonce, then the GCM ciphertext with its tag.
//
// Callers must pass additional authenticated data (aad) that binds the value
// to its place. For users.totp_secret_enc the aad is
// "users.totp_secret_enc:" + tenant id + ":" + user id, built by TOTPSecretAAD.
// Opening under a different aad or key fails.
package fieldcrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

const (
	keyLen     = 32
	nonceLen   = 12
	tagLen     = 16
	versionOne = 0x01
)

// Errors from Seal and Open. Their text never carries the key, plaintext or aad.
var (
	ErrInvalidKey     = errors.New("fieldcrypt: key must be exactly 32 bytes")
	ErrUnknownVersion = errors.New("fieldcrypt: unknown sealed value version")
	ErrMalformed      = errors.New("fieldcrypt: malformed sealed value")
	ErrDecrypt        = errors.New("fieldcrypt: authentication failed")
)

// Seal returns a version byte 0x01, a fresh 12 byte nonce from crypto/rand and
// the AES-256-GCM ciphertext with its tag. It refuses an empty plaintext.
func Seal(key, plaintext, aad []byte) ([]byte, error) {
	if len(key) != keyLen {
		return nil, ErrInvalidKey
	}
	if len(plaintext) == 0 {
		return nil, ErrMalformed
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalidKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalidKey
	}
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	out := make([]byte, 0, 1+nonceLen+len(ciphertext))
	out = append(out, versionOne)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

// Open reverses Seal. It checks the key length, the version byte and the
// minimum 1+12+16 byte shape before authenticating the ciphertext and tag with
// the given aad.
func Open(key, sealed, aad []byte) ([]byte, error) {
	if len(key) != keyLen {
		return nil, ErrInvalidKey
	}
	if len(sealed) < 1+nonceLen+tagLen {
		return nil, ErrMalformed
	}
	if sealed[0] != versionOne {
		return nil, ErrUnknownVersion
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalidKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalidKey
	}
	nonce := sealed[1 : 1+nonceLen]
	ciphertext := sealed[1+nonceLen:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// TOTPSecretAAD returns the aad binding a TOTP secret to its tenant and user:
// "users.totp_secret_enc:" + tenantID + ":" + userID.
func TOTPSecretAAD(tenantID, userID string) []byte {
	return []byte("users.totp_secret_enc:" + tenantID + ":" + userID)
}
