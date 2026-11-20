package psynotes

import (
	"crypto/rand"
	"errors"

	"newmill-platform/internal/fieldcrypt"
)

// dekLen is the length of a note's data key.
const dekLen = 32

var (
	// ErrSealed is returned when a sealed note does not open, for any
	// reason. Its text carries nothing.
	ErrSealed = errors.New("psynotes: sealed note did not open")
	// ErrKEK is returned for a key-encryption key that is not 32 bytes.
	ErrKEK = errors.New("psynotes: the field key must be 32 bytes")
)

// Sealed is a note as a store keeps it: the data key sealed with the field
// key (dek_enc) and the body sealed with the data key (body_enc).
type Sealed struct {
	DEK  []byte
	Body []byte
}

// BodyAAD binds a sealed body to its clinic, client, author and note.
func BodyAAD(tenantID, clientID, authorUserID, noteID string) []byte {
	return []byte("psychotherapy_notes.body_enc:" + tenantID + ":" + clientID + ":" + authorUserID + ":" + noteID)
}

// DEKAAD binds a sealed data key to its clinic, client, author and note.
func DEKAAD(tenantID, clientID, authorUserID, noteID string) []byte {
	return []byte("psychotherapy_notes.dek_enc:" + tenantID + ":" + clientID + ":" + authorUserID + ":" + noteID)
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// SealNote seals n's body with a fresh random data key, and the data key
// with kek, the field key. The plain data key is wiped before return.
func SealNote(kek []byte, n Note) (Sealed, error) {
	if len(kek) != dekLen {
		return Sealed{}, ErrKEK
	}
	dek := make([]byte, dekLen)
	defer zero(dek)
	if _, err := rand.Read(dek); err != nil {
		return Sealed{}, err
	}
	body, err := fieldcrypt.Seal(dek, []byte(n.Body), BodyAAD(n.TenantID, n.ClientID, n.AuthorUserID, n.ID))
	if err != nil {
		return Sealed{}, ErrSealed
	}
	sealedDEK, err := fieldcrypt.Seal(kek, dek, DEKAAD(n.TenantID, n.ClientID, n.AuthorUserID, n.ID))
	if err != nil {
		return Sealed{}, ErrSealed
	}
	return Sealed{DEK: sealedDEK, Body: body}, nil
}

// OpenNote opens s with kek for the note named by n's ids and returns the
// body. The plain data key is wiped before return.
func OpenNote(kek []byte, n Note, s Sealed) (string, error) {
	if len(kek) != dekLen {
		return "", ErrKEK
	}
	dek, err := fieldcrypt.Open(kek, s.DEK, DEKAAD(n.TenantID, n.ClientID, n.AuthorUserID, n.ID))
	if err != nil {
		return "", ErrSealed
	}
	defer zero(dek)
	body, err := fieldcrypt.Open(dek, s.Body, BodyAAD(n.TenantID, n.ClientID, n.AuthorUserID, n.ID))
	if err != nil {
		return "", ErrSealed
	}
	return string(body), nil
}
