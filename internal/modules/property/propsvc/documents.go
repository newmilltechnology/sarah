package propsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// DocumentInput is a file the office adds.
type DocumentInput struct {
	OwnerType   property.OwnerType
	OwnerID     string
	Title       string
	Kind        property.DocKind
	ContentType string
	Content     []byte
}

// ownerExists reports whether the record a document is filed under exists.
func (s *Service) ownerExists(ctx context.Context, tenantID string, t property.OwnerType, id string) error {
	var err error
	switch t {
	case property.OwnerProperty:
		_, err = s.store.GetProperty(ctx, tenantID, id)
	case property.OwnerUnit:
		_, err = s.store.GetUnit(ctx, tenantID, id)
	case property.OwnerLease:
		_, err = s.store.GetLease(ctx, tenantID, id)
	case property.OwnerResident:
		_, err = s.store.GetResident(ctx, tenantID, id)
	default:
		err = ErrNotFound
	}
	return err
}

// AddDocument files a document under a property, unit, lease or resident.
// Its SHA-256 is computed here; the store seals the bytes.
func (s *Service) AddDocument(ctx context.Context, a authz.Actor, in DocumentInput) (property.Document, error) {
	id, err := newID()
	if err != nil {
		return property.Document{}, err
	}
	st := step{action: ActionDocumentAdd, objType: ObjectDocument, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Document{}, err
	}
	sum := sha256.Sum256(in.Content)
	d := property.Document{ID: id, TenantID: a.TenantID, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Title: in.Title,
		Kind: in.Kind, ContentType: in.ContentType, Size: int64(len(in.Content)), SHA256: hex.EncodeToString(sum[:]),
		Synthetic: true, CreatedAt: s.now()}
	if d.Validate() != nil {
		return property.Document{}, s.deny(ctx, a, st)
	}
	return d, s.commit(ctx, a, st, func() error {
		if err := s.ownerExists(ctx, a.TenantID, d.OwnerType, d.OwnerID); err != nil {
			return err
		}
		return s.store.InsertDocument(ctx, d, in.Content, a.UserID)
	})
}

// GetDocument returns a document and its bytes, after checking the bytes
// still match their SHA-256. The read is audited.
func (s *Service) GetDocument(ctx context.Context, a authz.Actor, id string) (property.Document, []byte, error) {
	type both struct {
		d property.Document
		b []byte
	}
	v, err := load(ctx, s, a, ObjectDocument, id, func() (both, error) {
		d, b, err := s.store.GetDocument(ctx, a.TenantID, id)
		return both{d, b}, err
	})
	if err != nil {
		return property.Document{}, nil, err
	}
	st := step{action: ActionDocumentRead, objType: ObjectDocument, objID: id, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Document{}, nil, err
	}
	if v.d.ErasedAt != nil || v.d.Pending() {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeDenied)
		return property.Document{}, nil, ErrNotFoundClient
	}
	if v.d.ByUpload { // the bytes are read by the upload id, through the core
		return v.d, nil, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeAllowed)
	}
	sum := sha256.Sum256(v.b)
	if hex.EncodeToString(sum[:]) != v.d.SHA256 {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeError)
		return property.Document{}, nil, ErrInternal
	}
	return v.d, v.b, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeAllowed)
}

// ListDocuments returns the documents filed under one record, newest
// first, leaving out uploads not yet finished. The read is audited.
func (s *Service) ListDocuments(ctx context.Context, a authz.Actor, owner property.OwnerType, ownerID string) ([]property.Document, error) {
	if !ids.IsUUID(ownerID) {
		return nil, ErrInvalid
	}
	st := step{action: ActionDocumentRead, objType: ObjectDocument, objID: ownerID, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	all, err := s.store.ListDocuments(ctx, a.TenantID, owner, ownerID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, ownerID, OutcomeError)
		return nil, ErrInternal
	}
	out := make([]property.Document, 0, len(all))
	for _, d := range all {
		if !d.Pending() { // an unfinished upload is not a document yet
			out = append(out, d)
		}
	}
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, ownerID, OutcomeAllowed)
}
