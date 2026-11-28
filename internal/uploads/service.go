package uploads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Status of an upload.
const (
	StatusPending   = "pending"
	StatusComplete  = "complete"
	StatusAbandoned = "abandoned"
	StatusErased    = "erased"
)

// Record is an upload as the Store keeps it: the File (SHA256 is the value
// the uploader declared) and how far the chunks have come.
type Record struct {
	File
	Status    string
	NextChunk int
}

// Store keeps upload metadata per tenant. Implementations must be safe for
// concurrent use and must scope every call to tenantID.
type Store interface {
	Create(ctx context.Context, r Record) error
	Get(ctx context.Context, tenantID, id string) (Record, error) // ErrNotFound
	Advance(ctx context.Context, tenantID, id string, next int) error
	SetStatus(ctx context.Context, tenantID, id, status string, at time.Time) error
	Stale(ctx context.Context, tenantID string, before time.Time) ([]string, error)
	// Erase marks any upload not yet erased as erased.
	Erase(ctx context.Context, tenantID, id string, at time.Time) error
	// ByRef lists the uploads of one module kind and ref that are not erased.
	ByRef(ctx context.Context, tenantID, module, kind, ref string) ([]string, error)
}

// Audit labels. Rows carry ids and outcomes only.
const (
	ObjectType      = "upload"
	ActionStart     = "upload.start"
	ActionFinish    = "upload.finish"
	ActionRead      = "upload.read"
	ActionAbandon   = "upload.abandon"
	ActionErase     = "upload.erase"
	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeRejected = "rejected"
	auditSource     = "server"
)

// StartRequest is what the uploader declares before sending a byte.
type StartRequest struct {
	Module, Kind, Ref, ContentType, SHA256 string
	Size                                   int64
}

// Service runs uploads.
type Service struct {
	store  Store
	blobs  *Blobs
	writer *audit.Writer
	clock  func() time.Time

	mu    sync.RWMutex
	kinds map[string]Kind

	locks sync.Map // upload id -> *sync.Mutex
}

// New returns a Service. clock nil means time.Now.
func New(store Store, blobs *Blobs, writer *audit.Writer, clock func() time.Time) (*Service, error) {
	if store == nil || blobs == nil || writer == nil {
		return nil, ErrInternal
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, blobs: blobs, writer: writer, clock: clock, kinds: map[string]Kind{}}, nil
}

// Register adds a module's Kind.
func (s *Service) Register(k Kind) error {
	if !k.valid() {
		return ErrBadKind
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := k.Module + "." + k.Name
	if _, dup := s.kinds[key]; dup {
		return ErrBadKind
	}
	s.kinds[key] = k
	return nil
}

func (s *Service) kind(module, name string) (Kind, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.kinds[module+"."+name]
	return k, ok
}

func (s *Service) lock(id string) func() {
	m, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Service) record(ctx context.Context, a authz.Actor, action, id, outcome string) error {
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: a.TenantID, ActorUserID: a.UserID, Action: action,
		ObjectType: ObjectType, ObjectID: id, Outcome: outcome, Source: auditSource, At: s.clock().UTC(),
	}); err != nil {
		return ErrInternal
	}
	return nil
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled && a.MFAVerified
}

// Start checks the request and the module's MayUpload, and opens an upload.
func (s *Service) Start(ctx context.Context, a authz.Actor, req StartRequest) (string, error) {
	if !signedIn(a) {
		return "", ErrForbidden
	}
	k, ok := s.kind(req.Module, req.Kind)
	if !ok || !refRE.MatchString(req.Ref) || !shaRE.MatchString(req.SHA256) || req.Size <= 0 {
		return "", ErrInvalid
	}
	if req.Size > k.MaxBytes {
		return "", ErrTooLarge
	}
	if !k.allows(req.ContentType) {
		return "", ErrType
	}
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	if err := k.MayUpload(ctx, a, req.Ref); err != nil {
		if rerr := s.record(ctx, a, ActionStart, id, OutcomeDenied); rerr != nil {
			return "", rerr
		}
		return "", ErrForbidden
	}
	now := s.clock().UTC()
	r := Record{File: File{ID: id, TenantID: a.TenantID, Module: req.Module, Kind: req.Kind, Ref: req.Ref,
		ContentType: req.ContentType, SHA256: req.SHA256, CreatedBy: a.UserID, Size: req.Size, CreatedAt: now,
		Synthetic: true}, Status: StatusPending}
	if err := s.store.Create(ctx, r); err != nil {
		return "", ErrInternal
	}
	if err := s.record(ctx, a, ActionStart, id, OutcomeAllowed); err != nil {
		return "", err
	}
	return id, nil
}

// pending returns the caller's own pending upload.
func (s *Service) pending(ctx context.Context, a authz.Actor, id string) (Record, error) {
	if !signedIn(a) {
		return Record{}, ErrForbidden
	}
	if !ids.IsUUID(id) {
		return Record{}, ErrNotFound
	}
	r, err := s.store.Get(ctx, a.TenantID, id)
	if err != nil {
		return Record{}, err
	}
	// Someone else's upload is not found, so ids reveal nothing.
	if r.CreatedBy != a.UserID || r.Status != StatusPending {
		return Record{}, ErrNotFound
	}
	return r, nil
}

// PutChunk stores chunk n. Chunks come in order; the last one sent may be
// sent again, so a phone that lost the answer can resume.
func (s *Service) PutChunk(ctx context.Context, a authz.Actor, id string, n int, data []byte) error {
	unlock := s.lock(id)
	defer unlock()
	r, err := s.pending(ctx, a, id)
	if err != nil {
		return err
	}
	if n < 0 || n >= Chunks(r.Size) || (n != r.NextChunk && n != r.NextChunk-1) {
		return ErrOrder
	}
	if len(data) != chunkLen(r.Size, n) {
		return ErrInvalid
	}
	if n == 0 && !Sniff(r.ContentType, data) {
		s.abandon(ctx, a, r)
		return ErrType
	}
	if err := s.blobs.Put(a.TenantID, id, n, data); err != nil {
		return err
	}
	if n == r.NextChunk {
		if err := s.store.Advance(ctx, a.TenantID, id, n+1); err != nil {
			return ErrInternal
		}
	}
	return nil
}

// Finish checks every chunk against the declared size and SHA-256, asks the
// module again, marks the file complete and hands it to the module.
func (s *Service) Finish(ctx context.Context, a authz.Actor, id string) (File, error) {
	unlock := s.lock(id)
	defer unlock()
	r, err := s.pending(ctx, a, id)
	if err != nil {
		return File{}, err
	}
	k, ok := s.kind(r.Module, r.Kind)
	if !ok {
		return File{}, ErrInternal
	}
	if r.NextChunk != Chunks(r.Size) {
		return File{}, ErrOrder
	}
	h := sha256.New()
	rd := &reader{b: s.blobs, tenant: a.TenantID, id: id, total: Chunks(r.Size)}
	got, err := io.Copy(h, rd)
	if err != nil {
		return File{}, ErrInternal
	}
	if got != r.Size || hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		s.abandon(ctx, a, r)
		return File{}, ErrMismatch
	}
	if err := k.MayUpload(ctx, a, r.Ref); err != nil {
		s.abandon(ctx, a, r)
		if rerr := s.record(ctx, a, ActionFinish, id, OutcomeDenied); rerr != nil {
			return File{}, rerr
		}
		return File{}, ErrForbidden
	}
	if err := s.store.SetStatus(ctx, a.TenantID, id, StatusComplete, s.clock().UTC()); err != nil {
		return File{}, ErrInternal
	}
	if err := s.record(ctx, a, ActionFinish, id, OutcomeAllowed); err != nil {
		return File{}, err
	}
	if err := k.Attached(ctx, a, r.Ref, r.File); err != nil {
		return File{}, ErrInternal
	}
	return r.File, nil
}

// abandon drops a refused upload's chunks and marks it; best effort, the
// refusal is what the caller reports.
func (s *Service) abandon(ctx context.Context, a authz.Actor, r Record) {
	_ = s.blobs.Remove(r.TenantID, r.ID)
	_ = s.store.SetStatus(ctx, r.TenantID, r.ID, StatusAbandoned, s.clock().UTC())
	_ = s.record(ctx, a, ActionAbandon, r.ID, OutcomeRejected)
}

// Open returns a complete file and a reader of its bytes, after the
// module's MayRead. The caller closes the reader.
func (s *Service) Open(ctx context.Context, a authz.Actor, id string) (File, io.ReadCloser, error) {
	if !signedIn(a) {
		return File{}, nil, ErrForbidden
	}
	if !ids.IsUUID(id) {
		return File{}, nil, ErrNotFound
	}
	r, err := s.store.Get(ctx, a.TenantID, id)
	if err != nil {
		return File{}, nil, err
	}
	if r.Status != StatusComplete {
		return File{}, nil, ErrNotFound
	}
	k, ok := s.kind(r.Module, r.Kind)
	if !ok {
		return File{}, nil, ErrNotFound
	}
	if err := k.MayRead(ctx, a, r.Ref); err != nil {
		if rerr := s.record(ctx, a, ActionRead, id, OutcomeDenied); rerr != nil {
			return File{}, nil, rerr
		}
		return File{}, nil, ErrNotFound
	}
	if err := s.record(ctx, a, ActionRead, id, OutcomeAllowed); err != nil {
		return File{}, nil, err
	}
	return r.File, &reader{b: s.blobs, tenant: a.TenantID, id: id, total: Chunks(r.Size)}, nil
}

// ActionSeal is the audit action of a file the server made itself.
const ActionSeal = "upload.seal"

// Seal stores a file the server made itself (a generated PDF): the same
// checks as an upload (the kind's types and size, the first bytes), sealed
// in chunks the same way, complete at once. Only a system job may: the
// module that calls it has made its own decision and audit first. It does
// not call the kind's Attached.
func (s *Service) Seal(ctx context.Context, job authz.SystemJob, tenantID, module, kind, ref, contentType string, body []byte) (File, error) {
	if job.Check() != nil || !ids.IsUUID(tenantID) {
		return File{}, ErrForbidden
	}
	k, ok := s.kind(module, kind)
	if !ok || !refRE.MatchString(ref) || len(body) == 0 {
		return File{}, ErrInvalid
	}
	if int64(len(body)) > k.MaxBytes {
		return File{}, ErrTooLarge
	}
	if !k.allows(contentType) || !Sniff(contentType, body) {
		return File{}, ErrType
	}
	id, err := ids.NewUUID()
	if err != nil {
		return File{}, ErrInternal
	}
	sum := sha256.Sum256(body)
	now := s.clock().UTC()
	f := File{ID: id, TenantID: tenantID, Module: module, Kind: kind, Ref: ref, ContentType: contentType,
		SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)), CreatedAt: now, Synthetic: true}
	// created_by names a user; a server-made file has none, so the store
	// keeps the job's name out of it and the audit row names the job.
	if err := s.store.Create(ctx, Record{File: f, Status: StatusPending}); err != nil {
		return File{}, ErrInternal
	}
	for n := 0; n < Chunks(f.Size); n++ {
		end := (n + 1) * ChunkBytes
		if end > len(body) {
			end = len(body)
		}
		if err := s.blobs.Put(tenantID, id, n, body[n*ChunkBytes:end]); err != nil {
			_ = s.blobs.Remove(tenantID, id)
			_ = s.store.SetStatus(ctx, tenantID, id, StatusAbandoned, now)
			return File{}, err
		}
	}
	if err := s.store.Advance(ctx, tenantID, id, Chunks(f.Size)); err != nil {
		return File{}, ErrInternal
	}
	if err := s.store.SetStatus(ctx, tenantID, id, StatusComplete, now); err != nil {
		return File{}, ErrInternal
	}
	if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, Action: ActionSeal, ObjectType: ObjectType, ObjectID: id,
		Outcome: OutcomeAllowed, Source: job.Source(), At: now}); err != nil {
		return File{}, ErrInternal
	}
	return f, nil
}

// Erase removes a file's bytes for good and marks its row erased (a module's
// data deletion, such as a lease ending). Only a system job may: no route
// reaches it. Erasing an erased file again does nothing.
func (s *Service) Erase(ctx context.Context, job authz.SystemJob, tenantID, id string) error {
	if job.Check() != nil || !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return ErrForbidden
	}
	unlock := s.lock(id)
	defer unlock()
	r, err := s.store.Get(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if r.Status == StatusErased {
		return nil
	}
	if err := s.blobs.Remove(tenantID, id); err != nil {
		return err
	}
	if err := s.store.Erase(ctx, tenantID, id, s.clock().UTC()); err != nil {
		return ErrInternal
	}
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: tenantID, Action: ActionErase, ObjectType: ObjectType, ObjectID: id,
		Outcome: OutcomeAllowed, Source: job.Source(), At: s.clock().UTC(),
	}); err != nil {
		return ErrInternal
	}
	return nil
}

// Sweep abandons a tenant's uploads left unfinished for StaleAfter.
func (s *Service) Sweep(ctx context.Context, tenantID string) (int, error) {
	stale, err := s.store.Stale(ctx, tenantID, s.clock().UTC().Add(-StaleAfter))
	if err != nil {
		return 0, ErrInternal
	}
	n := 0
	for _, id := range stale {
		if err := s.blobs.Remove(tenantID, id); err != nil {
			continue
		}
		if err := s.store.SetStatus(ctx, tenantID, id, StatusAbandoned, s.clock().UTC()); err == nil {
			n++
		}
	}
	return n, nil
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu   sync.Mutex
	recs map[string]Record
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{recs: map[string]Record{}} }

// Create implements Store.
func (m *MemoryStore) Create(ctx context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.recs[r.ID]; dup {
		return errors.New("duplicate")
	}
	m.recs[r.ID] = r
	return nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, tenantID, id string) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[id]
	if !ok || r.TenantID != tenantID {
		return Record{}, ErrNotFound
	}
	return r, nil
}

// Advance implements Store.
func (m *MemoryStore) Advance(ctx context.Context, tenantID, id string, next int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[id]
	if !ok || r.TenantID != tenantID {
		return ErrNotFound
	}
	r.NextChunk = next
	m.recs[id] = r
	return nil
}

// SetStatus implements Store.
func (m *MemoryStore) SetStatus(ctx context.Context, tenantID, id, status string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[id]
	if !ok || r.TenantID != tenantID {
		return ErrNotFound
	}
	r.Status = status
	m.recs[id] = r
	return nil
}

// Erase implements Store.
func (m *MemoryStore) Erase(ctx context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[id]
	if !ok || r.TenantID != tenantID {
		return ErrNotFound
	}
	r.Status = StatusErased
	m.recs[id] = r
	return nil
}

// Stale implements Store.
func (m *MemoryStore) Stale(ctx context.Context, tenantID string, before time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, r := range m.recs {
		if r.TenantID == tenantID && r.Status == StatusPending && r.CreatedAt.Before(before) {
			out = append(out, id)
		}
	}
	return out, nil
}

// EraseRef erases every upload a module holds under one kind and ref,
// pending ones included (a record being deleted while a file for it is
// still coming in). Each goes through Erase, under the same per-upload lock
// as Finish, so a Finish either fails first or is erased after. It returns
// how many it erased.
func (s *Service) EraseRef(ctx context.Context, job authz.SystemJob, tenantID, module, kind, ref string) (int, error) {
	if job.Check() != nil || !ids.IsUUID(tenantID) {
		return 0, ErrForbidden
	}
	if !nameRE.MatchString(module) || !nameRE.MatchString(kind) || !refRE.MatchString(ref) {
		return 0, ErrInvalid
	}
	list, err := s.store.ByRef(ctx, tenantID, module, kind, ref)
	if err != nil {
		return 0, ErrInternal
	}
	n := 0
	for _, id := range list {
		if err := s.Erase(ctx, job, tenantID, id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ByRef implements Store.
func (m *MemoryStore) ByRef(ctx context.Context, tenantID, module, kind, ref string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, r := range m.recs {
		if r.TenantID == tenantID && r.Module == module && r.Kind == kind && r.Ref == ref && r.Status != StatusErased {
			out = append(out, id)
		}
	}
	return out, nil
}
