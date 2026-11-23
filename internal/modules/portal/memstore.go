package portal

import (
	"context"
	"crypto/subtle"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
)

// MemoryStore is a Store in memory, for tests and for running without a
// database. It seals answers and requesters with the field key as the
// PostgreSQL store does, so nothing it holds is in the clear. It is safe for
// concurrent use.
type MemoryStore struct {
	key []byte

	mu          sync.Mutex
	links       []Link
	held        map[string]bool // link ids a CompleteLink holds while its fn runs
	forms       []Form
	submissions []memSubmission
	bookings    []memBooking
}

type memSubmission struct {
	s      Submission // Answers is nil here
	sealed []byte
}

type memBooking struct {
	b                      BookingRequest // RequesterName and Contact are empty here
	sealedName, sealedCont []byte
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore sealing with key, the field
// key (32 bytes).
func NewMemoryStore(key []byte) (*MemoryStore, error) {
	if len(key) != 32 {
		return nil, errors.New("portal: a 32-byte field key is required")
	}
	return &MemoryStore{key: append([]byte(nil), key...)}, nil
}

func copyLink(l Link) Link {
	l.TokenHash = append([]byte(nil), l.TokenHash...)
	if l.UsedAt != nil {
		l.UsedAt = timePtr(*l.UsedAt)
	}
	if l.LockedAt != nil {
		l.LockedAt = timePtr(*l.LockedAt)
	}
	if l.RevokedAt != nil {
		l.RevokedAt = timePtr(*l.RevokedAt)
	}
	return l
}

func copyForm(f Form) Form {
	fields := make([]FormField, len(f.Fields))
	for i, fd := range f.Fields {
		fd.Options = append([]string(nil), fd.Options...)
		fields[i] = fd
	}
	f.Fields = fields
	return f
}

// InsertLink implements LinkStore.
func (m *MemoryStore) InsertLink(ctx context.Context, l Link) error {
	l, err := CheckLink(l)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, have := range m.links {
		if have.ID == l.ID || (have.TenantID == l.TenantID && subtle.ConstantTimeCompare(have.TokenHash, l.TokenHash) == 1) {
			return ErrDuplicate
		}
	}
	m.links = append(m.links, l)
	return nil
}

// linkIndex returns the index of the clinic's link id, or -1. m.mu is held.
func (m *MemoryStore) linkIndex(tenantID, id string) int {
	for i, l := range m.links {
		if l.TenantID == tenantID && l.ID == id {
			return i
		}
	}
	return -1
}

// LinkByTokenHash implements LinkStore.
func (m *MemoryStore) LinkByTokenHash(ctx context.Context, tenantID string, hash []byte) (Link, error) {
	if !ids.IsUUID(tenantID) || len(hash) != 32 {
		return Link{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links {
		if l.TenantID == tenantID && subtle.ConstantTimeCompare(l.TokenHash, hash) == 1 {
			return copyLink(l), nil
		}
	}
	return Link{}, ErrNotFound
}

// LinkByID implements LinkStore.
func (m *MemoryStore) LinkByID(ctx context.Context, tenantID, id string) (Link, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return Link{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.linkIndex(tenantID, id); i >= 0 {
		return copyLink(m.links[i]), nil
	}
	return Link{}, ErrNotFound
}

// RecordFailedCheck implements LinkStore.
func (m *MemoryStore) RecordFailedCheck(ctx context.Context, tenantID, id string, now time.Time, lockAt int) (int, bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || lockAt < 1 {
		return 0, false, ErrInvalid
	}
	now = micro(now)
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.linkIndex(tenantID, id)
	if i < 0 {
		return 0, false, ErrNotFound
	}
	l := &m.links[i]
	if l.State(now) != ReasonOK {
		return 0, false, ErrLinkUnusable
	}
	l.FailedChecks++
	locked := false
	if l.FailedChecks >= lockAt {
		l.LockedAt = timePtr(now)
		locked = true
	}
	return l.FailedChecks, locked, nil
}

// UseLink implements LinkStore.
func (m *MemoryStore) UseLink(ctx context.Context, tenantID, id string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.useLocked(tenantID, id, micro(now))
}

// useLocked marks the link used. m.mu is held.
func (m *MemoryStore) useLocked(tenantID, id string, now time.Time) error {
	i, err := m.usableLocked(tenantID, id, now)
	if err != nil {
		return err
	}
	m.links[i].UsedAt = timePtr(now)
	return nil
}

// usableLocked returns the index of the clinic's link id when it is usable
// at now and no CompleteLink holds it. m.mu is held.
func (m *MemoryStore) usableLocked(tenantID, id string, now time.Time) (int, error) {
	i := m.linkIndex(tenantID, id)
	if i < 0 {
		return -1, ErrNotFound
	}
	if m.links[i].State(now) != ReasonOK || m.held[id] {
		return -1, ErrLinkUnusable
	}
	return i, nil
}

// CompleteLink implements LinkStore. While fn runs the link is held: every
// other use of it, a second CompleteLink included, is ErrLinkUnusable. fn
// gets a nil tx. When fn fails the link is released unused, and a
// submission this store saved for the link meanwhile is taken back; writes
// fn made anywhere else are fn's own to undo.
func (m *MemoryStore) CompleteLink(ctx context.Context, tenantID, id string, now time.Time, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || fn == nil {
		return ErrInvalid
	}
	now = micro(now)
	m.mu.Lock()
	if _, err := m.usableLocked(tenantID, id, now); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.held == nil {
		m.held = map[string]bool{}
	}
	m.held[id] = true
	m.mu.Unlock()

	err := fn(ctx, nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.held, id)
	if err != nil {
		kept := m.submissions[:0]
		for _, ms := range m.submissions {
			if !(ms.s.TenantID == tenantID && ms.s.LinkID == id) {
				kept = append(kept, ms)
			}
		}
		m.submissions = kept
		return err
	}
	i := m.linkIndex(tenantID, id)
	m.links[i].UsedAt = timePtr(now)
	return nil
}

// RevokeLink implements LinkStore.
func (m *MemoryStore) RevokeLink(ctx context.Context, tenantID, id string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.linkIndex(tenantID, id)
	if i < 0 {
		return ErrNotFound
	}
	if m.links[i].RevokedAt == nil {
		m.links[i].RevokedAt = timePtr(micro(now))
	}
	return nil
}

// InsertForm implements FormStore.
func (m *MemoryStore) InsertForm(ctx context.Context, f Form) error {
	f, err := CheckForm(f)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, have := range m.forms {
		if have.ID == f.ID || (have.TenantID == f.TenantID && have.Name == f.Name && have.Version == f.Version) {
			return ErrDuplicate
		}
	}
	m.forms = append(m.forms, f)
	return nil
}

// FormByID implements FormStore.
func (m *MemoryStore) FormByID(ctx context.Context, tenantID, id string) (Form, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return Form{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.forms {
		if f.TenantID == tenantID && f.ID == id {
			return copyForm(f), nil
		}
	}
	return Form{}, ErrNotFound
}

// Submit implements SubmissionStore.
func (m *MemoryStore) Submit(ctx context.Context, s Submission) error {
	s, err := CheckSubmission(s)
	if err != nil {
		return err
	}
	return m.CompleteLink(ctx, s.TenantID, s.LinkID, s.SubmittedAt, func(ctx context.Context, tx pgx.Tx) error {
		return m.InsertSubmission(ctx, tx, s)
	})
}

// InsertSubmission implements SubmissionStore. tx is ignored: the link is
// held by the CompleteLink that calls this.
func (m *MemoryStore) InsertSubmission(ctx context.Context, _ pgx.Tx, s Submission) error {
	s, err := CheckSubmission(s)
	if err != nil {
		return err
	}
	sealed, err := SealAnswers(m.key, s)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	formOK := false
	for _, f := range m.forms {
		if f.TenantID == s.TenantID && f.ID == s.FormID && f.Version == s.FormVersion {
			formOK = true
		}
	}
	if !formOK {
		return ErrNotFound
	}
	for _, have := range m.submissions {
		if have.s.ID == s.ID {
			return ErrDuplicate
		}
		if have.s.LinkID == s.LinkID {
			return ErrLinkUnusable
		}
	}
	i := m.linkIndex(s.TenantID, s.LinkID)
	if i < 0 {
		return ErrNotFound
	}
	if l := m.links[i]; l.SubjectID != s.ClientID || l.RefID != s.FormID || l.Purpose != PurposeIntake {
		return ErrLinkUnusable
	}
	s.Answers = nil
	m.submissions = append(m.submissions, memSubmission{s: s, sealed: sealed})
	return nil
}

func (m *MemoryStore) open(ms memSubmission) (Submission, error) {
	s := ms.s
	a, err := OpenAnswers(m.key, ms.sealed, s.TenantID, s.ClientID, s.ID)
	if err != nil {
		return Submission{}, err
	}
	s.Answers = a
	return s, nil
}

// SubmissionByID implements SubmissionStore.
func (m *MemoryStore) SubmissionByID(ctx context.Context, tenantID, id string) (Submission, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return Submission{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ms := range m.submissions {
		if ms.s.TenantID == tenantID && ms.s.ID == id {
			return m.open(ms)
		}
	}
	return Submission{}, ErrNotFound
}

// SubmissionsForClient implements SubmissionStore.
func (m *MemoryStore) SubmissionsForClient(ctx context.Context, tenantID, clientID string) ([]Submission, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Submission
	for _, ms := range m.submissions {
		if ms.s.TenantID == tenantID && ms.s.ClientID == clientID {
			s, err := m.open(ms)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SubmittedAt.Before(out[j].SubmittedAt) })
	return out, nil
}

// InsertBookingRequest implements BookingStore.
func (m *MemoryStore) InsertBookingRequest(ctx context.Context, b BookingRequest) error {
	b, err := CheckBookingRequest(b)
	if err != nil {
		return err
	}
	name, contact, err := SealRequester(m.key, b)
	if err != nil {
		return err
	}
	b.RequesterName, b.RequesterContact = "", ""
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, have := range m.bookings {
		if have.b.ID == b.ID {
			return ErrDuplicate
		}
	}
	m.bookings = append(m.bookings, memBooking{b: b, sealedName: name, sealedCont: contact})
	return nil
}

func (m *MemoryStore) openBooking(mb memBooking) (BookingRequest, error) {
	b := mb.b
	if b.DecidedAt != nil {
		b.DecidedAt = timePtr(*b.DecidedAt)
	}
	if err := OpenRequester(m.key, mb.sealedName, mb.sealedCont, &b); err != nil {
		return BookingRequest{}, err
	}
	return b, nil
}

// BookingRequestByID implements BookingStore.
func (m *MemoryStore) BookingRequestByID(ctx context.Context, tenantID, id string) (BookingRequest, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return BookingRequest{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mb := range m.bookings {
		if mb.b.TenantID == tenantID && mb.b.ID == id {
			return m.openBooking(mb)
		}
	}
	return BookingRequest{}, ErrNotFound
}

// BookingRequests implements BookingStore.
func (m *MemoryStore) BookingRequests(ctx context.Context, tenantID, status string) ([]BookingRequest, error) {
	if !ids.IsUUID(tenantID) || !ValidStatusFilter(status) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []BookingRequest
	for _, mb := range m.bookings {
		if mb.b.TenantID == tenantID && (status == "" || mb.b.Status == status) {
			b, err := m.openBooking(mb)
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// DecideBookingRequest implements BookingStore.
func (m *MemoryStore) DecideBookingRequest(ctx context.Context, tenantID, id, status, decidedBy, appointmentID string, at time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || !ids.IsUUID(decidedBy) || at.IsZero() || !checkDecision(status, appointmentID) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.bookings {
		b := &m.bookings[i].b
		if b.TenantID != tenantID || b.ID != id {
			continue
		}
		if !CanDecide(b.Status, status) {
			return ErrBadTransition
		}
		b.Status, b.DecidedBy, b.DecidedAt, b.AppointmentID = status, decidedBy, timePtr(micro(at)), appointmentID
		return nil
	}
	return ErrNotFound
}

// Forms implements FormStore.
func (m *MemoryStore) Forms(ctx context.Context, tenantID string) ([]Form, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Form
	for _, f := range m.forms {
		if f.TenantID == tenantID {
			out = append(out, copyForm(f))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}

// LinksForSubject implements LinkStore.
func (m *MemoryStore) LinksForSubject(ctx context.Context, tenantID, subjectID string) ([]Link, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(subjectID) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Link
	for _, l := range m.links {
		if l.TenantID == tenantID && l.SubjectID == subjectID {
			out = append(out, copyLink(l))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
