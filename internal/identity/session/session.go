package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
)

const TokenBytes = 32

var ErrInvalidSession = errors.New("invalid session")

type Session struct {
	ID         string
	TenantID   string
	UserID     string
	CreatedAt  time.Time
	LastSeenAt time.Time
	RevokedAt  *time.Time
}

func NewToken() (string, error) {
	buf := make([]byte, TokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
