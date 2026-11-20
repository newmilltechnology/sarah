// Package keys keeps the FIDO2 security keys a user may use as the second
// factor beside the authenticator app (Nicky's decision D5, 2026-11-02;
// queue task 674). A key is never deleted: removing it sets RemovedAt and it
// stops counting. A user holds at most MaxActiveKeys active keys.
//
// A Key's credential id and public key are not secrets in the way a password
// is, but they are still never printed or logged: String, GoString and
// LogValue show only the key's, the clinic's and the user's ids.
package keys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
)

// MaxActiveKeys is how many active keys one user may hold.
const MaxActiveKeys = 5

// MaxNameRunes is the longest key name, after trimming.
const MaxNameRunes = 40

// maxCredentialIDBytes is the WebAuthn limit on a credential id.
const maxCredentialIDBytes = 1023

var (
	// ErrNotFound is returned when the clinic has no such active key, or it
	// is not the user's.
	ErrNotFound = errors.New("keys: not found")
	// ErrInvalidID is returned when a tenant, user or key id is not a
	// lower-case canonical uuid.
	ErrInvalidID = errors.New("keys: invalid id")
	// ErrInvalidKey is returned for a key with no credential id or public
	// key, a bad name or no creation time, and by MarkUsed for a sign count
	// that does not go up.
	ErrInvalidKey = errors.New("keys: invalid key")
	// ErrTooManyKeys is returned by Add when the user already holds
	// MaxActiveKeys active keys.
	ErrTooManyKeys = errors.New("keys: too many keys")
	// ErrDuplicate is returned by Add when the clinic already has a key with
	// that credential id, or a key with that id.
	ErrDuplicate = errors.New("keys: duplicate key")
)

// Key is one security key of one user.
type Key struct {
	ID             string
	TenantID       string
	UserID         string
	CredentialID   []byte `json:"-"`
	PublicKey      []byte `json:"-"`
	AAGUID         []byte `json:"-"`
	SignCount      uint32
	BackupEligible bool
	BackupState    bool
	Name           string
	CreatedAt      time.Time
	LastUsedAt     *time.Time
	RemovedAt      *time.Time
	Synthetic      bool
}

// String shows ids only.
func (k Key) String() string {
	return fmt.Sprintf("Key{ID:%s, TenantID:%s, UserID:%s}", k.ID, k.TenantID, k.UserID)
}

// GoString shows ids only.
func (k Key) GoString() string {
	return fmt.Sprintf("keys.Key{ID:%q, TenantID:%q, UserID:%q}", k.ID, k.TenantID, k.UserID)
}

// LogValue shows ids only.
func (k Key) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("tenant_id", k.TenantID),
		slog.String("user_id", k.UserID),
	)
}

// Store keeps keys. Implementations must be safe for concurrent use.
type Store interface {
	// Add saves k as an active key.
	Add(ctx context.Context, k Key) error
	// ListActive returns the user's keys that are not removed, oldest first.
	ListActive(ctx context.Context, tenantID, userID string) ([]Key, error)
	// MarkUsed records a successful use: the new sign count and the time.
	// A sign count that is not greater than the stored one is ErrInvalidKey,
	// unless both are 0 (some keys always report 0).
	MarkUsed(ctx context.Context, tenantID, keyID string, signCount uint32, at time.Time) error
	// Remove sets RemovedAt on one of the user's active keys. A key of
	// another user is ErrNotFound, as a missing one is.
	Remove(ctx context.Context, tenantID, userID, keyID string, at time.Time) error
}

// CheckIDs returns ErrInvalidID unless every id is a lower-case canonical
// uuid.
func CheckIDs(idList ...string) error {
	for _, id := range idList {
		if !ids.IsUUID(id) {
			return ErrInvalidID
		}
	}
	return nil
}

// NormalizeName trims a key name and reports whether it is 1 to
// MaxNameRunes characters of valid UTF-8.
func NormalizeName(name string) (string, bool) {
	n := strings.TrimSpace(name)
	if n == "" || !utf8.ValidString(n) || utf8.RuneCountInString(n) > MaxNameRunes {
		return "", false
	}
	return n, true
}

// CheckKey refuses a key before it is saved and returns it with its name
// trimmed and its times in UTC whole microseconds.
func CheckKey(k Key) (Key, error) {
	if err := CheckIDs(k.ID, k.TenantID, k.UserID); err != nil {
		return Key{}, err
	}
	name, ok := NormalizeName(k.Name)
	if !ok || len(k.CredentialID) == 0 || len(k.CredentialID) > maxCredentialIDBytes ||
		len(k.PublicKey) == 0 || k.CreatedAt.IsZero() || k.RemovedAt != nil {
		return Key{}, ErrInvalidKey
	}
	k.Name = name
	k.CreatedAt = stamp(k.CreatedAt)
	if k.LastUsedAt != nil {
		t := stamp(*k.LastUsedAt)
		k.LastUsedAt = &t
	}
	return k, nil
}

// SignCountAdvances reports whether next may follow stored: greater, or
// both 0.
func SignCountAdvances(stored, next uint32) bool {
	return next > stored || (next == 0 && stored == 0)
}

// stamp is the time a store keeps: UTC in whole microseconds.
func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// MemoryStore is a Store in memory, for tests, scoped by clinic. It is safe
// for concurrent use.
type MemoryStore struct {
	mu   sync.Mutex
	keys []Key
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

// clone copies the byte slices, so callers never share the store's.
func clone(k Key) Key {
	k.CredentialID = append([]byte(nil), k.CredentialID...)
	k.PublicKey = append([]byte(nil), k.PublicKey...)
	if k.AAGUID != nil {
		k.AAGUID = append([]byte(nil), k.AAGUID...)
	}
	return k
}

// Add implements Store.
func (s *MemoryStore) Add(ctx context.Context, k Key) error {
	k, err := CheckKey(k)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := 0
	for _, have := range s.keys {
		if have.TenantID != k.TenantID {
			continue
		}
		if have.ID == k.ID || string(have.CredentialID) == string(k.CredentialID) {
			return ErrDuplicate
		}
		if have.UserID == k.UserID && have.RemovedAt == nil {
			active++
		}
	}
	if active >= MaxActiveKeys {
		return ErrTooManyKeys
	}
	s.keys = append(s.keys, clone(k))
	return nil
}

// ListActive implements Store.
func (s *MemoryStore) ListActive(ctx context.Context, tenantID, userID string) ([]Key, error) {
	if err := CheckIDs(tenantID, userID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Key
	for _, k := range s.keys {
		if k.TenantID == tenantID && k.UserID == userID && k.RemovedAt == nil {
			out = append(out, clone(k))
		}
	}
	return out, nil
}

// MarkUsed implements Store.
func (s *MemoryStore) MarkUsed(ctx context.Context, tenantID, keyID string, signCount uint32, at time.Time) error {
	if err := CheckIDs(tenantID, keyID); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		k := &s.keys[i]
		if k.TenantID != tenantID || k.ID != keyID || k.RemovedAt != nil {
			continue
		}
		if !SignCountAdvances(k.SignCount, signCount) {
			return ErrInvalidKey
		}
		used := stamp(at)
		k.SignCount = signCount
		k.LastUsedAt = &used
		return nil
	}
	return ErrNotFound
}

// Remove implements Store.
func (s *MemoryStore) Remove(ctx context.Context, tenantID, userID, keyID string, at time.Time) error {
	if err := CheckIDs(tenantID, userID, keyID); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		k := &s.keys[i]
		if k.TenantID == tenantID && k.UserID == userID && k.ID == keyID && k.RemovedAt == nil {
			removed := stamp(at)
			k.RemovedAt = &removed
			return nil
		}
	}
	return ErrNotFound
}
