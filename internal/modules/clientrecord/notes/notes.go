// Package notes keeps the clinical progress notes in a client's chart (the
// Progress Notes module adopts it; Work Order 000197).
//
// A note is a draft while its author works on it, then signed. A signed note
// is final: nothing changes or deletes it. A correction is a new note of kind
// addendum that names the signed note it amends. A draft is seen, edited,
// signed or discarded by its author only. A note is free text or one of the
// structured formats in formats.go. The text is
// clinical PHI (phiguard.P2): the core decision allows a clinician on the
// client's care team to read and write, an admin to read, and front desk
// nothing; every read and every write, allowed or refused, is audited.
// Stores keep the text sealed with the field key (internal/fieldcrypt),
// bound to its clinic, client and note id.
//
// A Note's Body is never printed or logged: String, GoString and LogValue
// show ids only.
package notes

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

// Kinds of note.
const (
	KindSession  = "session"
	KindAddendum = "addendum"
)

// Statuses of a note. An empty status in a Note given to Check means signed,
// so callers written before drafts keep working.
const (
	StatusDraft  = "draft"
	StatusSigned = "signed"
)

// MaxBodyRunes is the longest note body.
const MaxBodyRunes = 20000

var (
	// ErrInvalid is returned for a note with a bad id, kind, date or body,
	// or an addendum that names no note.
	ErrInvalid = errors.New("notes: invalid note")
	// ErrNotFound is returned when an addendum names a note the client does
	// not have.
	ErrNotFound = errors.New("notes: not found")
	// ErrDuplicate is returned when a note with that id exists.
	ErrDuplicate = errors.New("notes: duplicate note")
)

// Note is one clinical note.
type Note struct {
	ID           string
	TenantID     string
	ClientID     string
	AuthorUserID string
	Kind         string
	AmendsNoteID string // set only on an addendum
	SessionDate  time.Time
	Body         string `json:"-"`
	CreatedAt    time.Time
	Synthetic    bool
	// Status is StatusDraft or StatusSigned.
	Status string
	// Format is one of the formats in formats.go.
	Format string
	// AppointmentID is empty, or the appointment the session was.
	AppointmentID string
	// SignedAt is when the note was signed; zero on a draft.
	SignedAt time.Time
	// UpdatedAt is when a draft was last edited; zero until then.
	UpdatedAt time.Time
}

// String shows ids only.
func (n Note) String() string {
	return fmt.Sprintf("Note{ID:%s, TenantID:%s, ClientID:%s}", n.ID, n.TenantID, n.ClientID)
}

// GoString shows ids only.
func (n Note) GoString() string {
	return fmt.Sprintf("notes.Note{ID:%q, TenantID:%q, ClientID:%q}", n.ID, n.TenantID, n.ClientID)
}

// LogValue shows ids only.
func (n Note) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", n.ID),
		slog.String("tenant_id", n.TenantID),
		slog.String("client_id", n.ClientID),
	)
}

// Store keeps notes. Implementations must be safe for concurrent use.
type Store interface {
	// Insert saves a checked note. An addendum whose AmendsNoteID is not a
	// note of the same client is ErrNotFound.
	Insert(ctx context.Context, n Note) error
	// ListForClient returns the client's notes, drafts included, oldest first;
	// the Service decides who sees a draft.
	ListForClient(ctx context.Context, tenantID, clientID string) ([]Note, error)
}

// Check refuses a note before it is saved and returns it with its body
// trimmed and its times in UTC whole microseconds (SessionDate a date only).
// An empty Status is signed and an empty Format is free text; a signed note
// with no SignedAt is signed as of CreatedAt; a draft has no SignedAt. A
// structured format's body must be the encoding EncodeSections makes.
func Check(n Note) (Note, error) {
	for _, id := range []string{n.ID, n.TenantID, n.ClientID, n.AuthorUserID} {
		if !ids.IsUUID(id) {
			return Note{}, ErrInvalid
		}
	}
	switch n.Kind {
	case KindSession:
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
	if n.AppointmentID != "" && !ids.IsUUID(n.AppointmentID) {
		return Note{}, ErrInvalid
	}
	if n.Status == "" {
		n.Status = StatusSigned
	}
	if n.Format == "" {
		n.Format = FormatFree
	}
	if _, ok := Sections(n.Format); !ok {
		return Note{}, ErrInvalid
	}
	body := strings.TrimSpace(n.Body)
	if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > MaxBodyRunes {
		return Note{}, ErrInvalid
	}
	if n.Format != FormatFree {
		if _, err := DecodeSections(n.Format, body); err != nil {
			return Note{}, ErrInvalid
		}
	}
	if n.SessionDate.IsZero() || n.CreatedAt.IsZero() {
		return Note{}, ErrInvalid
	}
	n.Body = body
	y, m, d := n.SessionDate.Date()
	n.SessionDate = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	n.CreatedAt = n.CreatedAt.UTC().Truncate(time.Microsecond)
	switch n.Status {
	case StatusSigned:
		if n.SignedAt.IsZero() {
			n.SignedAt = n.CreatedAt
		}
		n.SignedAt = n.SignedAt.UTC().Truncate(time.Microsecond)
	case StatusDraft:
		if !n.SignedAt.IsZero() {
			return Note{}, ErrInvalid
		}
	default:
		return Note{}, ErrInvalid
	}
	if !n.UpdatedAt.IsZero() {
		n.UpdatedAt = n.UpdatedAt.UTC().Truncate(time.Microsecond)
	}
	return n, nil
}

// MemoryStore is a Store and a DraftStore in memory, for tests. It is safe
// for concurrent use.
type MemoryStore struct {
	mu    sync.Mutex
	notes []Note
}

var _ DraftStore = (*MemoryStore)(nil)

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
		if n.Kind == KindAddendum && have.ID == n.AmendsNoteID && have.TenantID == n.TenantID && have.ClientID == n.ClientID {
			amended = true
		}
	}
	if !amended {
		return ErrNotFound
	}
	s.notes = append(s.notes, n)
	return nil
}

// ListForClient implements Store.
func (s *MemoryStore) ListForClient(ctx context.Context, tenantID, clientID string) ([]Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Note
	for _, n := range s.notes {
		if n.TenantID == tenantID && n.ClientID == clientID {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
