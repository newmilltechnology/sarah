package propsvc

// Documents over the core's upload path: a signed lease the administrator
// scanned to one PDF, or any document too large to send whole. The office
// first starts the document (owner, title, kind, and the file's type, size
// and SHA-256); its id is the ref of the upload that follows. The core
// checks the bytes against that size and SHA-256 and seals them in its
// upload folder; Attached then records the upload on the document. The
// file is read through the core's /v1/uploads/{id}, after mayReadDocument.

import (
	"context"
	"errors"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// ActionDocumentAttach is the audit action for a finished document upload.
const ActionDocumentAttach = "property.document_attach"

// KindDocument is the upload kind of a document.
const KindDocument = "document"

// DocumentStart is what the office declares before a document's upload.
type DocumentStart struct {
	OwnerType   property.OwnerType
	OwnerID     string
	Title       string
	Kind        property.DocKind
	ContentType string
	Size        int64
	SHA256      string
}

// documentKind is the upload kind for documents.
func (s *Service) documentKind() uploads.Kind {
	return uploads.Kind{Module: UploadModule, Name: KindDocument, MaxBytes: property.MaxUploadedDocumentBytes,
		Types: property.UploadTypes, MayUpload: s.mayUploadDocument, MayRead: s.mayReadDocument, Attached: s.attachedDocument}
}

// StartDocument files a document whose bytes follow over the upload path,
// for the administrator only (Nicky: the scanner is the administrator's).
// It stays pending, and out of every list, until its upload is complete.
func (s *Service) StartDocument(ctx context.Context, a authz.Actor, in DocumentStart) (property.Document, error) {
	id, err := newID()
	if err != nil {
		return property.Document{}, err
	}
	st := step{action: ActionDocumentAdd, objType: ObjectDocument, objID: id, class: phiguard.P1, act: authz.ActionWrite,
		adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Document{}, err
	}
	d := property.Document{ID: id, TenantID: a.TenantID, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Title: in.Title,
		Kind: in.Kind, ContentType: in.ContentType, Size: in.Size, SHA256: in.SHA256, ByUpload: true, CreatedBy: a.UserID,
		Synthetic: true, CreatedAt: s.now()}
	if d.Validate() != nil {
		return property.Document{}, s.deny(ctx, a, st)
	}
	return d, s.commit(ctx, a, st, func() error {
		if err := s.ownerExists(ctx, a.TenantID, d.OwnerType, d.OwnerID); err != nil {
			return err
		}
		return s.store.InsertDocument(ctx, d, nil, a.UserID)
	})
}

// uploadedDocument loads a document by an upload's ref; anything else is
// not found.
func (s *Service) uploadedDocument(ctx context.Context, a authz.Actor, ref string) (property.Document, error) {
	if !ids.IsUUID(ref) || !ids.IsUUID(a.TenantID) {
		return property.Document{}, ErrNotFoundClient
	}
	d, _, err := s.store.GetDocument(ctx, a.TenantID, ref)
	if errors.Is(err, ErrNotFound) {
		return property.Document{}, ErrNotFoundClient
	}
	if err != nil {
		return property.Document{}, ErrInternal
	}
	if !d.ByUpload {
		return property.Document{}, ErrNotFoundClient
	}
	return d, nil
}

// mayUploadDocument is the core's check before an upload's first byte and
// again at its finish: the document is pending, the caller started it, and
// is still the administrator.
func (s *Service) mayUploadDocument(ctx context.Context, a authz.Actor, ref string) error {
	d, err := s.uploadedDocument(ctx, a, ref)
	if err != nil {
		return err
	}
	st := step{action: ActionDocumentAttach, objType: ObjectDocument, objID: d.ID, class: phiguard.P1, act: authz.ActionWrite,
		adminOnly: true, needsOn: true}
	if !d.Pending() || d.CreatedBy != a.UserID {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, d.ID, OutcomeDenied)
		return ErrForbidden
	}
	return s.allow(ctx, a, st)
}

// mayReadDocument is the core's check before serving a document's file.
// The read is audited.
func (s *Service) mayReadDocument(ctx context.Context, a authz.Actor, ref string) error {
	d, err := s.uploadedDocument(ctx, a, ref)
	if err != nil {
		return err
	}
	st := step{action: ActionDocumentRead, objType: ObjectDocument, objID: d.ID, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	if d.UploadID == "" || d.ErasedAt != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, d.ID, OutcomeDenied)
		return ErrNotFoundClient
	}
	return s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, d.ID, OutcomeAllowed)
}

// attachedDocument records a complete file on its pending document, once
// the file is the one the document declared.
func (s *Service) attachedDocument(ctx context.Context, a authz.Actor, ref string, f uploads.File) error {
	d, err := s.uploadedDocument(ctx, a, ref)
	if err != nil {
		return err
	}
	st := step{action: ActionDocumentAttach, objType: ObjectDocument, objID: d.ID}
	if !d.Pending() || d.CreatedBy != a.UserID || f.Module != UploadModule || f.Kind != KindDocument || f.Ref != ref ||
		f.TenantID != a.TenantID || f.Size != d.Size || f.SHA256 != d.SHA256 || f.ContentType != d.ContentType || !ids.IsUUID(f.ID) {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, d.ID, OutcomeDenied)
		return ErrForbidden
	}
	return s.commit(ctx, a, st, func() error { return s.store.AttachDocument(ctx, a.TenantID, d.ID, f.ID) })
}
