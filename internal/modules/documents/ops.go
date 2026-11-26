package documents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/uploads"
)

// Start is what staff declare before a document's file is uploaded.
type Start struct {
	OwnerType, OwnerID, Title, ContentType string
	Size                                   int64
	SHA256                                 string // lower-case hex
}

// Put is a file the server made itself, such as a generated PDF.
type Put struct {
	OwnerType, OwnerID, Title, ContentType string
	Body                                   []byte
}

// prepare runs the checks Start and Put share, in order: a signed-in
// actor, the owner's checks, the staff role, the upload path, and the
// business's limits. It returns a pending document, not yet stored.
func (s *Service) prepare(ctx context.Context, a authz.Actor, action, id, ownerType, ownerID, title, contentType string, size int64, sum string) (Document, *uploads.Service, error) {
	if !active(a) {
		return Document{}, nil, s.refuse(ctx, a, action, id, OutcomeDenied, ErrForbidden)
	}
	if _, err := s.ownerFor(ctx, a, action, id, ownerType, ownerID, authz.ActionWrite); err != nil {
		return Document{}, nil, err
	}
	if !staffWriter(a.Role) {
		return Document{}, nil, s.refuse(ctx, a, action, id, OutcomeDenied, ErrForbidden)
	}
	files := s.files.Load()
	if files == nil {
		return Document{}, nil, s.refuse(ctx, a, action, id, OutcomeError, ErrInternal)
	}
	lim, err := LoadLimits(ctx, s.settings, a.TenantID)
	if err != nil {
		return Document{}, nil, s.refuse(ctx, a, action, id, OutcomeError, ErrInternal)
	}
	d := Document{ID: id, TenantID: a.TenantID, OwnerType: ownerType, OwnerID: ownerID, Title: title,
		ContentType: contentType, Size: size, SHA256: sum, CreatedBy: a.UserID, CreatedAt: s.now(), Synthetic: true}
	if !lim.Allows(contentType, size) || d.Validate() != nil {
		return Document{}, nil, s.refuse(ctx, a, action, id, OutcomeDenied, ErrInvalid)
	}
	return d, files, nil
}

// Start files a pending document whose file follows over the core's upload
// path: its id is the upload's ref (module Name, kind UploadKind). It stays
// out of every list until the upload is complete.
func (s *Service) Start(ctx context.Context, a authz.Actor, in Start) (Document, error) {
	id, err := newID()
	if err != nil {
		return Document{}, err
	}
	d, _, err := s.prepare(ctx, a, ActionStart, id, in.OwnerType, in.OwnerID, in.Title, in.ContentType, in.Size, in.SHA256)
	if err != nil {
		return Document{}, err
	}
	if err := s.record(ctx, a, ActionStart, ObjectDocument, id, OutcomeAllowed); err != nil {
		return Document{}, err
	}
	if err := s.store.Insert(ctx, d); err != nil {
		return Document{}, s.mapped(ctx, a, ActionStart, id, err)
	}
	return d, nil
}

// Put files a document the server made itself: the same checks as Start,
// its size and SHA-256 taken from the body, sealed through the core's
// upload path as the documents system job. It is ready on return.
func (s *Service) Put(ctx context.Context, a authz.Actor, in Put) (Document, error) {
	id, err := newID()
	if err != nil {
		return Document{}, err
	}
	sum := sha256.Sum256(in.Body)
	d, files, err := s.prepare(ctx, a, ActionPut, id, in.OwnerType, in.OwnerID, in.Title, in.ContentType,
		int64(len(in.Body)), hex.EncodeToString(sum[:]))
	if err != nil {
		return Document{}, err
	}
	if !uploads.Sniff(in.ContentType, in.Body) {
		return Document{}, s.refuse(ctx, a, ActionPut, id, OutcomeDenied, ErrInvalid)
	}
	if err := s.record(ctx, a, ActionPut, ObjectDocument, id, OutcomeAllowed); err != nil {
		return Document{}, err
	}
	if err := s.store.Insert(ctx, d); err != nil {
		return Document{}, s.mapped(ctx, a, ActionPut, id, err)
	}
	f, err := files.Seal(ctx, authz.SystemJob{Name: JobName}, a.TenantID, Name, UploadKind, id, in.ContentType, in.Body)
	if err != nil {
		return Document{}, s.refuse(ctx, a, ActionPut, id, OutcomeError, ErrInternal)
	}
	if f.Size != d.Size || f.SHA256 != d.SHA256 {
		return Document{}, s.refuse(ctx, a, ActionPut, id, OutcomeError, ErrInternal)
	}
	if err := s.store.Attach(ctx, a.TenantID, id, f.ID); err != nil {
		return Document{}, s.mapped(ctx, a, ActionPut, id, err)
	}
	d.UploadID = f.ID
	return d, nil
}

// List returns the ready documents of one record, newest first, leaving
// out pending and erased ones. The read is audited.
func (s *Service) List(ctx context.Context, a authz.Actor, ownerType, ownerID string) ([]Document, error) {
	if !active(a) {
		return nil, s.refuse(ctx, a, ActionList, "", OutcomeDenied, ErrNotFoundClient)
	}
	if _, err := s.ownerFor(ctx, a, ActionList, "", ownerType, ownerID, authz.ActionRead); err != nil {
		return nil, err
	}
	all, err := s.store.List(ctx, a.TenantID, ownerType, ownerID)
	if err != nil {
		return nil, s.refuse(ctx, a, ActionList, "", OutcomeError, ErrInternal)
	}
	out := make([]Document, 0, len(all))
	for _, d := range all {
		if d.Status() == Ready {
			out = append(out, d)
		}
	}
	if err := s.record(ctx, a, ActionList, ownerType, ownerID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Get returns one document's metadata, any status; a pending one only to
// the staff member who started it. The read is audited.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (Document, error) {
	if !active(a) {
		return Document{}, s.refuse(ctx, a, ActionGet, "", OutcomeDenied, ErrNotFoundClient)
	}
	d, err := s.load(ctx, a, ActionGet, id)
	if err != nil {
		return Document{}, err
	}
	if _, err := s.ownerFor(ctx, a, ActionGet, id, d.OwnerType, d.OwnerID, authz.ActionRead); err != nil {
		return Document{}, err
	}
	if d.Status() == Pending && d.CreatedBy != a.UserID {
		return Document{}, s.refuse(ctx, a, ActionGet, id, OutcomeDenied, ErrNotFoundClient)
	}
	if err := s.record(ctx, a, ActionGet, ObjectDocument, id, OutcomeAllowed); err != nil {
		return Document{}, err
	}
	return d, nil
}

// Erase erases a document, for an administrator only: the audit row first,
// then the row is marked erased (never deleted), then the file's bytes are
// removed for good through the core as the documents system job. Erasing
// an erased document again retries the bytes' removal.
func (s *Service) Erase(ctx context.Context, a authz.Actor, id string) error {
	if !active(a) {
		return s.refuse(ctx, a, ActionErase, "", OutcomeDenied, ErrForbidden)
	}
	d, err := s.load(ctx, a, ActionErase, id)
	if err != nil {
		return err
	}
	if _, err := s.ownerFor(ctx, a, ActionErase, id, d.OwnerType, d.OwnerID, authz.ActionRead); err != nil {
		return err
	}
	if a.Role != authz.RoleAdmin {
		return s.refuse(ctx, a, ActionErase, id, OutcomeDenied, ErrForbidden)
	}
	files := s.files.Load()
	if d.UploadID != "" && d.FileErasedAt == nil && files == nil {
		return s.refuse(ctx, a, ActionErase, id, OutcomeError, ErrInternal)
	}
	if err := s.record(ctx, a, ActionErase, ObjectDocument, id, OutcomeAllowed); err != nil {
		return err
	}
	if err := s.store.Erase(ctx, a.TenantID, id, a.UserID, s.now()); err != nil {
		return s.mapped(ctx, a, ActionErase, id, err)
	}
	if d.UploadID == "" || d.FileErasedAt != nil {
		return nil
	}
	if err := files.Erase(ctx, authz.SystemJob{Name: JobName}, a.TenantID, d.UploadID); err != nil {
		return s.refuse(ctx, a, ActionErase, id, OutcomeError, ErrInternal)
	}
	if err := s.store.MarkFileErased(ctx, a.TenantID, id, s.now()); err != nil {
		return s.refuse(ctx, a, ActionErase, id, OutcomeError, ErrInternal)
	}
	return nil
}
