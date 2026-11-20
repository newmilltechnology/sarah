package notes

import (
	"context"
	"errors"
	"sort"
	"time"

	"newmill-platform/internal/ids"
)

// ErrSigned is returned for a change to a signed note: it cannot be edited,
// signed again or discarded. Its text carries no input.
var ErrSigned = errors.New("notes: note is signed")

// DraftStore is a Store that also keeps drafts. The PostgreSQL store and
// MemoryStore implement it; the Service's draft calls need it.
type DraftStore interface {
	Store
	// Get returns one note of the client, draft or signed.
	Get(ctx context.Context, tenantID, clientID, noteID string) (Note, error)
	// UpdateDraft saves a draft's Format, AppointmentID, SessionDate, Body
	// and UpdatedAt, and nothing else. Only a draft by the same author of
	// the same tenant and client: ErrNotFound otherwise, ErrSigned for a
	// signed note.
	UpdateDraft(ctx context.Context, n Note) error
	// SignDraft makes the author's draft signed as of signedAt.
	SignDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string, signedAt time.Time) error
	// DeleteDraft removes the author's draft.
	DeleteDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string) error
}

// Overdue returns the drafts in list whose session date (the start of that
// day, UTC) plus dueHours is before now, oldest session first.
func Overdue(list []Note, now time.Time, dueHours int) []Note {
	var out []Note
	for _, n := range list {
		if n.Status != StatusDraft {
			continue
		}
		y, m, d := n.SessionDate.Date()
		due := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Add(time.Duration(dueHours) * time.Hour)
		if due.Before(now) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SessionDate.Before(out[j].SessionDate) })
	return out
}

func (s *MemoryStore) find(tenantID, clientID, noteID string) int {
	for i, n := range s.notes {
		if n.ID == noteID && n.TenantID == tenantID && n.ClientID == clientID {
			return i
		}
	}
	return -1
}

// draftOf returns the index of the author's draft, or an error.
func (s *MemoryStore) draftOf(tenantID, clientID, noteID, authorUserID string) (int, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(noteID) || !ids.IsUUID(authorUserID) {
		return -1, ErrInvalid
	}
	i := s.find(tenantID, clientID, noteID)
	if i < 0 || s.notes[i].AuthorUserID != authorUserID {
		return -1, ErrNotFound
	}
	if s.notes[i].Status != StatusDraft {
		return -1, ErrSigned
	}
	return i, nil
}

// Get implements DraftStore.
func (s *MemoryStore) Get(ctx context.Context, tenantID, clientID, noteID string) (Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(noteID) {
		return Note{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(tenantID, clientID, noteID)
	if i < 0 {
		return Note{}, ErrNotFound
	}
	return s.notes[i], nil
}

// UpdateDraft implements DraftStore.
func (s *MemoryStore) UpdateDraft(ctx context.Context, n Note) error {
	n, err := Check(n)
	if err != nil {
		return err
	}
	if n.Status != StatusDraft {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.draftOf(n.TenantID, n.ClientID, n.ID, n.AuthorUserID)
	if err != nil {
		return err
	}
	have := &s.notes[i]
	have.Format, have.AppointmentID, have.SessionDate = n.Format, n.AppointmentID, n.SessionDate
	have.Body, have.UpdatedAt = n.Body, n.UpdatedAt
	return nil
}

// SignDraft implements DraftStore.
func (s *MemoryStore) SignDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string, signedAt time.Time) error {
	if signedAt.IsZero() {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.draftOf(tenantID, clientID, noteID, authorUserID)
	if err != nil {
		return err
	}
	s.notes[i].Status = StatusSigned
	s.notes[i].SignedAt = signedAt.UTC().Truncate(time.Microsecond)
	return nil
}

// DeleteDraft implements DraftStore.
func (s *MemoryStore) DeleteDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.draftOf(tenantID, clientID, noteID, authorUserID)
	if err != nil {
		return err
	}
	s.notes = append(s.notes[:i], s.notes[i+1:]...)
	return nil
}
