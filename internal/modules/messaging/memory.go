package messaging

import (
	"context"
	"sort"
	"sync"
	"time"
)

// MemoryStore is a Store in memory, for tests. It is safe for concurrent
// use.
type MemoryStore struct {
	mu    sync.Mutex
	convs map[string]ConvRow
	msgs  map[string][]MsgRow
	atts  map[string]AttRow
	reads map[string]int
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{convs: map[string]ConvRow{}, msgs: map[string][]MsgRow{}, atts: map[string]AttRow{}, reads: map[string]int{}}
}

func readKey(tenantID, convID, kind, id string) string {
	return tenantID + "|" + convID + "|" + kind + "|" + id
}

func cloneBytes(b []byte) []byte { return append([]byte(nil), b...) }

// Create implements Store.
func (s *MemoryStore) Create(ctx context.Context, c ConvRow, m MsgRow, atts []AttRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.convs[c.ID]; dup {
		return ErrStoreConflict
	}
	m.Seq = 1
	c.LastSeq = 1
	c.LastMessageAt = m.CreatedAt
	sideSeq(&c, m)
	c.SubjectEnc = cloneBytes(c.SubjectEnc)
	m.BodyEnc = cloneBytes(m.BodyEnc)
	s.convs[c.ID] = c
	s.msgs[c.ID] = []MsgRow{m}
	for _, a := range atts {
		a.NameEnc = cloneBytes(a.NameEnc)
		s.atts[a.ID] = a
	}
	return nil
}

func sideSeq(c *ConvRow, m MsgRow) {
	if m.AuthorKind == KindStaff {
		c.LastStaffSeq = m.Seq
		at := m.CreatedAt
		c.LastStaffAt = &at
	} else {
		c.LastCustomerSeq = m.Seq
	}
}

// Append implements Store.
func (s *MemoryStore) Append(ctx context.Context, tenantID, convID string, m MsgRow, atts []AttRow, reopen bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return 0, ErrStoreNotFound
	}
	if (c.Status == StatusClosed && !reopen) || c.LastSeq >= MaxMessages {
		return 0, ErrStoreConflict
	}
	if c.Status == StatusClosed {
		c.Status, c.ClosedBy, c.ClosedAt = StatusOpen, "", nil
	}
	c.LastSeq++
	m.Seq = c.LastSeq
	c.LastMessageAt = m.CreatedAt
	sideSeq(&c, m)
	m.BodyEnc = cloneBytes(m.BodyEnc)
	s.convs[convID] = c
	s.msgs[convID] = append(s.msgs[convID], m)
	for _, a := range atts {
		a.NameEnc = cloneBytes(a.NameEnc)
		s.atts[a.ID] = a
	}
	return m.Seq, nil
}

// Get implements Store.
func (s *MemoryStore) Get(ctx context.Context, tenantID, convID string) (ConvRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return ConvRow{}, ErrStoreNotFound
	}
	c.SubjectEnc = cloneBytes(c.SubjectEnc)
	return c, nil
}

// List implements Store.
func (s *MemoryStore) List(ctx context.Context, tenantID string, f Filter) ([]ConvRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ConvRow
	for _, c := range s.convs {
		if c.TenantID != tenantID || (f.Status != "" && c.Status != f.Status) || (f.CustomerID != "" && c.CustomerID != f.CustomerID) {
			continue
		}
		c.SubjectEnc = cloneBytes(c.SubjectEnc)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastMessageAt.Equal(out[j].LastMessageAt) {
			return out[i].LastMessageAt.After(out[j].LastMessageAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > MaxList {
		out = out[:MaxList]
	}
	return out, nil
}

// Messages implements Store.
func (s *MemoryStore) Messages(ctx context.Context, tenantID, convID string) ([]MsgRow, []AttRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return nil, nil, ErrStoreNotFound
	}
	msgs := make([]MsgRow, 0, len(s.msgs[convID]))
	for _, m := range s.msgs[convID] {
		m.BodyEnc = cloneBytes(m.BodyEnc)
		msgs = append(msgs, m)
	}
	var atts []AttRow
	for _, a := range s.atts {
		if a.ConversationID == convID && a.TenantID == tenantID {
			a.NameEnc = cloneBytes(a.NameEnc)
			atts = append(atts, a)
		}
	}
	sort.Slice(atts, func(i, j int) bool { return atts[i].ID < atts[j].ID })
	return msgs, atts, nil
}

// SetStatus implements Store.
func (s *MemoryStore) SetStatus(ctx context.Context, tenantID, convID, status, by string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return ErrStoreNotFound
	}
	c.Status = status
	if status == StatusClosed {
		c.ClosedBy, c.ClosedAt = by, &at
	} else {
		c.ClosedBy, c.ClosedAt = "", nil
	}
	s.convs[convID] = c
	return nil
}

// MarkRead implements Store.
func (s *MemoryStore) MarkRead(ctx context.Context, tenantID, convID, readerKind, readerID string, seq int, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return ErrStoreNotFound
	}
	k := readKey(tenantID, convID, readerKind, readerID)
	if seq > s.reads[k] {
		s.reads[k] = seq
	}
	return nil
}

// Reads implements Store.
func (s *MemoryStore) Reads(ctx context.Context, tenantID, readerKind, readerID string, convIDs []string) (map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(convIDs))
	for _, id := range convIDs {
		if n, ok := s.reads[readKey(tenantID, id, readerKind, readerID)]; ok {
			out[id] = n
		}
	}
	return out, nil
}

// Attachment implements Store.
func (s *MemoryStore) Attachment(ctx context.Context, tenantID, attID string) (AttRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.atts[attID]
	if !ok || a.TenantID != tenantID {
		return AttRow{}, ErrStoreNotFound
	}
	a.NameEnc = cloneBytes(a.NameEnc)
	return a, nil
}

// AttachUpload implements Store.
func (s *MemoryStore) AttachUpload(ctx context.Context, tenantID, attID, uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.atts[attID]
	if !ok || a.TenantID != tenantID {
		return ErrStoreNotFound
	}
	if a.Status != AttachmentPending {
		return ErrStoreConflict
	}
	a.Status, a.UploadID = AttachmentReady, uploadID
	s.atts[attID] = a
	return nil
}

// DueAlerts implements Store.
func (s *MemoryStore) DueAlerts(ctx context.Context, tenantID string, before time.Time) ([]ConvRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ConvRow
	for _, c := range s.convs {
		if c.TenantID == tenantID && c.LastStaffSeq > c.LastAlertSeq && c.LastStaffAt != nil && !c.LastStaffAt.After(before) {
			c.SubjectEnc = cloneBytes(c.SubjectEnc)
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > MaxList {
		out = out[:MaxList]
	}
	return out, nil
}

// SetAlerted implements Store.
func (s *MemoryStore) SetAlerted(ctx context.Context, tenantID, convID string, seq int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[convID]
	if !ok || c.TenantID != tenantID {
		return ErrStoreNotFound
	}
	if seq > c.LastAlertSeq && seq <= c.LastStaffSeq {
		c.LastAlertSeq = seq
		s.convs[convID] = c
	}
	return nil
}
