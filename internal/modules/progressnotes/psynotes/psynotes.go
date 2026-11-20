// Package psynotes keeps psychotherapy notes (phiguard.P3): a clinician's
// notes on a private counselling session, kept apart from the rest of the
// record.
//
// Only a note's author can ever read it, and only while a clinician on the
// client's care team (the core decision's rule i, which no switch loosens).
// An admin, front desk, or another clinician on the same team cannot. Every
// write and read, allowed or refused, is audited with ids only. A note is
// final once saved; a correction is an addendum by the same author. Stores
// seal each note with its own data key, sealed in turn with the field key
// (envelope.go). Notes are never part of an export of the general record
// (export.go).
//
// A Note's Body is never printed or logged: String, GoString and LogValue
// show ids only.
package psynotes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
)

// Kinds of psychotherapy note.
const (
	KindNote     = "note"
	KindAddendum = "addendum"
)

// MaxBodyRunes is the longest note body.
const MaxBodyRunes = 20000

var (
	// ErrInvalid is returned for a note with a bad id, kind, date or body.
	ErrInvalid = errors.New("psynotes: invalid note")
	// ErrNotFound is returned when an addendum names a note that is not the
	// same author's note of the same client.
	ErrNotFound = errors.New("psynotes: not found")
	// ErrDuplicate is returned when a note with that id exists.
	ErrDuplicate = errors.New("psynotes: duplicate note")
)

// Note is one psychotherapy note.
type Note struct {
	ID            string
	TenantID      string
	ClientID      string
	AuthorUserID  string
	Kind          string
	AmendsNoteID  string // set only on an addendum
	AppointmentID string // empty, or the appointment the session was
	SessionDate   time.Time
	Body          string `json:"-"`
	CreatedAt     time.Time
	Synthetic     bool
}

// String shows ids only.
func (n Note) String() string {
	return fmt.Sprintf("PsychotherapyNote{ID:%s, TenantID:%s, ClientID:%s}", n.ID, n.TenantID, n.ClientID)
}

// GoString shows ids only.
func (n Note) GoString() string {
	return fmt.Sprintf("psynotes.Note{ID:%q, TenantID:%q, ClientID:%q}", n.ID, n.TenantID, n.ClientID)
}

// LogValue shows ids only.
func (n Note) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", n.ID),
		slog.String("tenant_id", n.TenantID),
		slog.String("client_id", n.ClientID),
	)
}

// Store keeps psychotherapy notes. Implementations must be safe for
// concurrent use.
type Store interface {
	// Insert saves a checked note. An addendum whose AmendsNoteID is not a
	// note of the same tenant, client and author is ErrNotFound.
	Insert(ctx context.Context, n Note) error
	// ListForAuthor returns the author's notes for the client, oldest
	// first, and nobody else's.
	ListForAuthor(ctx context.Context, tenantID, clientID, authorUserID string) ([]Note, error)
}

// Check refuses a note before it is saved and returns it with its body
// trimmed, SessionDate a date in UTC and CreatedAt in UTC whole
// microseconds.
func Check(n Note) (Note, error) {
	for _, id := range []string{n.ID, n.TenantID, n.ClientID, n.AuthorUserID} {
		if !ids.IsUUID(id) {
			return Note{}, ErrInvalid
		}
	}
	if n.AppointmentID != "" && !ids.IsUUID(n.AppointmentID) {
		return Note{}, ErrInvalid
	}
	switch n.Kind {
	case KindNote:
		if n.AmendsNoteID != "" {
			return Note{}, ErrInvalid
		}
	case KindAddendum:
		if !ids.IsUUID(n.AmendsNoteID) {
			return Note{}, ErrInvalid
		}
	default:
		return Note{}, ErrInvalid
	}
	body := strings.TrimSpace(n.Body)
	if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > MaxBodyRunes {
		return Note{}, ErrInvalid
	}
	if n.SessionDate.IsZero() || n.CreatedAt.IsZero() {
		return Note{}, ErrInvalid
	}
	n.Body = body
	y, m, d := n.SessionDate.Date()
	n.SessionDate = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	n.CreatedAt = n.CreatedAt.UTC().Truncate(time.Microsecond)
	return n, nil
}

// MemoryStore is a Store in memory, for tests. It keeps plain text; the
// PostgreSQL store seals every note.
type MemoryStore struct {
	mu    sync.Mutex
	notes []Note
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

// Insert implements Store.
func (s *MemoryStore) Insert(ctx context.Context, n Note) error {
	n, err := Check(n)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	amended := n.Kind != KindAddendum
	for _, have := range s.notes {
		if have.ID == n.ID {
			return ErrDuplicate
		}
		if n.Kind == KindAddendum && have.ID == n.AmendsNoteID && have.TenantID == n.TenantID &&
			have.ClientID == n.ClientID && have.AuthorUserID == n.AuthorUserID {
			amended = true
		}
	}
	if !amended {
		return ErrNotFound
	}
	s.notes = append(s.notes, n)
	return nil
}

// ListForAuthor implements Store.
func (s *MemoryStore) ListForAuthor(ctx context.Context, tenantID, clientID, authorUserID string) ([]Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(authorUserID) {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Note
	for _, n := range s.notes {
		if n.TenantID == tenantID && n.ClientID == clientID && n.AuthorUserID == authorUserID {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
