package documents

// A document's file over the core's upload path. Staff first Start the
// document (owner, title, and the file's type, size and SHA-256); its id is
// the ref of the upload that follows. The core checks the bytes against
// that size and SHA-256 and seals them in its upload folder; Attached then
// records the upload on the document. The file is read through the core's
// /v1/uploads/{id}, after mayRead.

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/uploads"
)

// UploadKindDef is the documents module's upload kind. Its size and types
// are the most any business may allow; Start holds each business to its
// own settings.
func (s *Service) UploadKindDef() uploads.Kind {
	return uploads.Kind{Module: Name, Name: UploadKind, MaxBytes: uploads.MaxFile,
		Types:     append([]string(nil), uploads.KnownTypes...),
		MayUpload: s.mayUpload, MayRead: s.mayRead, Attached: s.attached}
}

// byRef loads the document an upload's ref names; anything else is not
// found.
func (s *Service) byRef(ctx context.Context, a authz.Actor, action, ref string) (Document, error) {
	if !active(a) || !ids.IsUUID(ref) {
		return Document{}, s.refuse(ctx, a, action, "", OutcomeDenied, ErrNotFoundClient)
	}
	return s.load(ctx, a, action, ref)
}

// mayUpload is the core's check before an upload's first byte and again at
// its finish: the document is pending, the caller started it, the owner
// still allows the write, and the caller is still staff.
func (s *Service) mayUpload(ctx context.Context, a authz.Actor, ref string) error {
	d, err := s.byRef(ctx, a, ActionAttach, ref)
	if err != nil {
		return err
	}
	if d.Status() != Pending || d.CreatedBy != a.UserID {
		return s.refuse(ctx, a, ActionAttach, d.ID, OutcomeDenied, ErrForbidden)
	}
	if _, err := s.ownerFor(ctx, a, ActionAttach, d.ID, d.OwnerType, d.OwnerID, authz.ActionWrite); err != nil {
		return err
	}
	if !staffWriter(a.Role) {
		return s.refuse(ctx, a, ActionAttach, d.ID, OutcomeDenied, ErrForbidden)
	}
	return nil
}

// mayRead is the core's check before serving a document's file: the
// owner allows the read and the document is ready. Pending or erased is
// not found. The read is audited.
func (s *Service) mayRead(ctx context.Context, a authz.Actor, ref string) error {
	d, err := s.byRef(ctx, a, ActionRead, ref)
	if err != nil {
		return err
	}
	if _, err := s.ownerFor(ctx, a, ActionRead, d.ID, d.OwnerType, d.OwnerID, authz.ActionRead); err != nil {
		return err
	}
	if d.Status() != Ready {
		return s.refuse(ctx, a, ActionRead, d.ID, OutcomeDenied, ErrNotFoundClient)
	}
	return s.record(ctx, a, ActionRead, ObjectDocument, d.ID, OutcomeAllowed)
}

// attached records a complete file on its pending document, once the file
// is the one the document declared.
func (s *Service) attached(ctx context.Context, a authz.Actor, ref string, f uploads.File) error {
	d, err := s.byRef(ctx, a, ActionAttach, ref)
	if err != nil {
		return err
	}
	if d.Status() != Pending || d.CreatedBy != a.UserID || f.Module != Name || f.Kind != UploadKind || f.Ref != ref ||
		f.TenantID != a.TenantID || f.Size != d.Size || f.SHA256 != d.SHA256 || f.ContentType != d.ContentType || !ids.IsUUID(f.ID) {
		return s.refuse(ctx, a, ActionAttach, d.ID, OutcomeDenied, ErrForbidden)
	}
	if err := s.record(ctx, a, ActionAttach, ObjectDocument, d.ID, OutcomeAllowed); err != nil {
		return err
	}
	if err := s.store.Attach(ctx, a.TenantID, d.ID, f.ID); err != nil {
		return s.mapped(ctx, a, ActionAttach, d.ID, err)
	}
	return nil
}
