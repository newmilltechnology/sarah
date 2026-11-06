package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const TokenBytes = 32

var (
	ErrInvalidSession  = errors.New("invalid session")
	ErrInvalidTenantID = errors.New("session: tenant id is not a lower-case canonical uuid")
)

type Session struct {
	ID            string
	TenantID      string
	UserID        string
	CreatedAt     time.Time
	LastSeenAt    time.Time
	RevokedAt     *time.Time
	MFAVerifiedAt *time.Time
}

func NewToken(tenantID string) (string, error) {
	if !isCanonicalUUID(tenantID) {
		return "", ErrInvalidTenantID
	}
	buf := make([]byte, TokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return tenantID + "." + base64.RawURLEncoding.EncodeToString(buf), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func ParseToken(token string) (string, error) {
	dot := strings.IndexByte(token, '.')
	if dot < 0 {
		return "", ErrInvalidSession
	}
	tenantID := token[:dot]
	secret := token[dot+1:]
	if !isCanonicalUUID(tenantID) {
		return "", ErrInvalidSession
	}
	if len(secret) != base64.RawURLEncoding.EncodedLen(TokenBytes) {
		return "", ErrInvalidSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(raw) != TokenBytes {
		return "", ErrInvalidSession
	}
	return tenantID, nil
}

func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return false
		}
	}
	return true
}
