package fieldcrypt

import (
	"bytes"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

func randomKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, keyLen)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func syntheticPlaintext() []byte {
	return []byte("SYNTH-totp-secret-value")
}

func syntheticAAD() []byte {
	return TOTPSecretAAD("1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d", "0a1b2c3d-0e4f-4567-89ab-cdef01234567")
}

func TestSealOpenRoundTrip(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()

	sealed, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	opened, err := Open(key, sealed, aad)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Errorf("Open returned %d bytes; want the original plaintext", len(opened))
	}
	if len(sealed) != 1+nonceLen+len(plaintext)+tagLen {
		t.Errorf("sealed length = %d; want %d", len(sealed), 1+nonceLen+len(plaintext)+tagLen)
	}
	if sealed[0] != versionOne {
		t.Errorf("sealed version byte = %#x; want %#x", sealed[0], versionOne)
	}
}

func TestSealUsesFreshNonce(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()

	first, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("first Seal: %v", err)
	}
	second, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if bytes.Equal(first, second) {
		t.Error("two Seals of the same plaintext returned the same bytes")
	}
	if bytes.Equal(first[1:1+nonceLen], second[1:1+nonceLen]) {
		t.Error("two Seals reused the same nonce")
	}
}

func TestOpenRejectsAnySingleByteChange(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()
	sealed, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	for i := 1; i < len(sealed); i++ {
		changed := make([]byte, len(sealed))
		copy(changed, sealed)
		changed[i] ^= 0x01
		if _, err := Open(key, changed, aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("Open after flipping byte %d = %v; want ErrDecrypt", i, err)
		}
	}
}

func TestOpenRejectsDifferentAADOrKey(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()
	sealed, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	otherAAD := TOTPSecretAAD("a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "0a1b2c3d-0e4f-4567-89ab-cdef01234567")
	if _, err := Open(key, sealed, otherAAD); !errors.Is(err, ErrDecrypt) {
		t.Errorf("Open with different aad = %v; want ErrDecrypt", err)
	}

	otherKey := randomKey(t)
	if _, err := Open(otherKey, sealed, aad); !errors.Is(err, ErrDecrypt) {
		t.Errorf("Open with different key = %v; want ErrDecrypt", err)
	}
}

func TestOpenRejectsUnknownVersion(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()
	sealed, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	sealed[0] = 0x02
	if _, err := Open(key, sealed, aad); !errors.Is(err, ErrUnknownVersion) {
		t.Errorf("Open with version 0x02 = %v; want ErrUnknownVersion", err)
	}
}

func TestMalformedInputs(t *testing.T) {
	key := randomKey(t)
	aad := syntheticAAD()

	if _, err := Seal(key, nil, aad); !errors.Is(err, ErrMalformed) {
		t.Errorf("Seal of empty plaintext = %v; want ErrMalformed", err)
	}
	if _, err := Seal(key, []byte{}, aad); !errors.Is(err, ErrMalformed) {
		t.Errorf("Seal of zero-length plaintext = %v; want ErrMalformed", err)
	}

	for n := 0; n < 1+nonceLen+tagLen; n++ {
		input := make([]byte, n)
		if _, err := Open(key, input, aad); !errors.Is(err, ErrMalformed) {
			t.Errorf("Open of %d byte input = %v; want ErrMalformed", n, err)
		}
	}
}

func TestInvalidKeyLengths(t *testing.T) {
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()

	for _, n := range []int{16, 31} {
		key := make([]byte, n)
		if _, err := Seal(key, plaintext, aad); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Seal with %d byte key = %v; want ErrInvalidKey", n, err)
		}
		if _, err := Open(key, make([]byte, 1+nonceLen+tagLen), aad); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Open with %d byte key = %v; want ErrInvalidKey", n, err)
		}
	}
}

func TestErrorsDoNotCarryValues(t *testing.T) {
	key := randomKey(t)
	plaintext := syntheticPlaintext()
	aad := syntheticAAD()
	sealed, err := Seal(key, plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	var errs []error
	for _, n := range []int{0, 15, 1 + nonceLen + tagLen} {
		_, err := Open(key, make([]byte, n), aad)
		if err != nil {
			errs = append(errs, err)
		}
	}
	_, err = Seal(make([]byte, 16), plaintext, aad)
	if err != nil {
		errs = append(errs, err)
	}
	_, err = Open(randomKey(t), sealed, syntheticAAD())
	if err != nil {
		errs = append(errs, err)
	}

	for _, e := range errs {
		text := e.Error()
		for _, value := range [][]byte{plaintext, key, aad} {
			if strings.Contains(text, string(value)) {
				t.Errorf("error text contains a plaintext, key or aad value: %q", text)
			}
		}
	}
}
