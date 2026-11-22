package videovisits

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewToken(t *testing.T) {
	a, ha, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	b, _, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if len(a) != 43 || TokenLen != 43 {
		t.Fatalf("secret length %d, TokenLen %d, want 43", len(a), TokenLen)
	}
	if a == b {
		t.Fatal("two tokens were the same")
	}
	if HashToken(a) != ha {
		t.Fatal("hash does not match HashToken(secret)")
	}
}

func TestCheckToken(t *testing.T) {
	secret, hash, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	other, _, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	now := time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)
	used := now.Add(-time.Minute)
	good := JoinToken{Role: GuestRole, Hash: hash, ExpiresAt: now.Add(time.Hour)}
	if err := CheckToken(good, secret, now); err != nil {
		t.Fatal("a good token was refused")
	}
	usedTok := good
	usedTok.UsedAt = &used
	plus := "+" + secret[1:]
	cases := []struct {
		name   string
		tok    JoinToken
		secret string
		now    time.Time
	}{
		{"wrong secret", good, other, now},
		{"used", usedTok, secret, now},
		{"at expiry", good, secret, good.ExpiresAt},
		{"after expiry", good, secret, good.ExpiresAt.Add(time.Second)},
		{"too short", good, secret[:42], now},
		{"plus sign", JoinToken{Hash: HashToken(plus), ExpiresAt: good.ExpiresAt}, plus, now},
		{"empty", good, "", now},
		{"empty with empty hash", JoinToken{Hash: HashToken(""), ExpiresAt: good.ExpiresAt}, "", now},
	}
	for _, c := range cases {
		err := CheckToken(c.tok, c.secret, c.now)
		if !errors.Is(err, ErrTokenRefused) {
			t.Errorf("%s: got %v, want ErrTokenRefused", c.name, err)
		}
		if err != nil && strings.Contains(err.Error(), c.secret) && c.secret != "" {
			t.Errorf("%s: error text carries the secret", c.name)
		}
	}
}
