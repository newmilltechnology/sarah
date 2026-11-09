package ids

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
)

var ErrInvalidUUID = errors.New("ids: invalid uuid")

func ParseUUID(s string) ([16]byte, error) {
	var b [16]byte
	if len(s) != 36 {
		return b, ErrInvalidUUID
	}

	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return b, ErrInvalidUUID
			}
			continue
		}

		v, ok := lowerHexDigit(s[i])
		if !ok {
			return b, ErrInvalidUUID
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	if digits != 32 {
		return b, ErrInvalidUUID
	}
	return b, nil
}

func IsUUID(s string) bool {
	_, err := ParseUUID(s)
	return err == nil
}

func FormatUUID(b [16]byte) string {
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func NewUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("ids: generate uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return FormatUUID(b), nil
}

func lowerHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}
