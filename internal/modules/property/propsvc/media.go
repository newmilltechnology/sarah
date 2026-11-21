package propsvc

import (
	"context"
	"errors"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// Photos and short videos of a repair. The bytes go through the core's
// upload path; this module keeps a media row per file and decides who may
// send and see it. The order is: StartMedia makes the row (with the phone's
// location), the phone uploads with the row's id as the ref, and the core
// calls Attached when the file is complete, which records the server's
// receive time and the file's SHA-256.

// Audit actions for media.
const (
	ActionMediaStart  = "property.media_start"
	ActionMediaAttach = "property.media_attach"
	ActionMediaRead   = "property.media_read"
)

// ObjectMedia is a photo or video of a request.
const ObjectMedia = "property_media"

// The upload kinds this module declares.
const (
	UploadModule     = "property"
	KindRequestPhoto = "request_photo"
	KindRequestVideo = "request_video"

	// MaxPhotoBytes and MaxVideoBytes bound one file. A phone's two-minute
	// 1080p video is well under the video cap.
	MaxPhotoBytes = 30 << 20
	MaxVideoBytes = 300 << 20
)

func uploadKindFor(k property.MediaKind) string {
	if k == property.Video {
		return KindRequestVideo
	}
	return KindRequestPhoto
}

// UploadKinds are this module's kinds for server.DataDeps.Uploads.
func (s *Service) UploadKinds() []uploads.Kind {
	return []uploads.Kind{
		{Module: UploadModule, Name: KindRequestPhoto, MaxBytes: MaxPhotoBytes, Types: []string{"image/jpeg", "image/png", "image/heic"},
			MayUpload: s.mayUpload(property.Photo), MayRead: s.mayRead, Attached: s.attached(property.Photo)},
		{Module: UploadModule, Name: KindRequestVideo, MaxBytes: MaxVideoBytes, Types: []string{"video/mp4", "video/quicktime"},
			MayUpload: s.mayUpload(property.Video), MayRead: s.mayRead, Attached: s.attached(property.Video)},
		s.documentKind(),
	}
}

// MediaInput is what the phone or the office sends before an upload.
type MediaInput struct {
	Kind     property.MediaKind
	Phase    property.Phase
	Location *property.Location
}

// StartMedia makes the media row for one photo or video of a request and
// returns it; its ID is the ref of the upload that follows. A field worker
// may add media only to their own open job; the office, only the
// administrator.
func (s *Service) StartMedia(ctx context.Context, a authz.Actor, requestID string, in MediaInput) (property.Media, error) {
	id, err := newID()
	if err != nil {
		return property.Media{}, err
	}
	if err := s.mayAddTo(ctx, a, ActionMediaStart, requestID); err != nil {
		return property.Media{}, err
	}
	m := property.Media{ID: id, TenantID: a.TenantID, RequestID: requestID, Kind: in.Kind, Phase: in.Phase, Location: in.Location,
		CreatedBy: a.UserID, Synthetic: true, CreatedAt: s.now()}
	st := step{action: ActionMediaStart, objType: ObjectMedia, objID: id}
	if m.Validate() != nil {
		return property.Media{}, s.deny(ctx, a, st)
	}
	return m, s.commit(ctx, a, st, func() error { return s.store.InsertMedia(ctx, m) })
}

// mayAddTo checks that a may add media to the request: a field worker's
// own open job, or any request for the administrator. Refusals are audited.
func (s *Service) mayAddTo(ctx context.Context, a authz.Actor, action, requestID string) error {
	if authz.PropertyRole(a.Role) {
		_, _, err := s.fieldRequest(ctx, a, action, requestID)
		return err
	}
	if !ids.IsUUID(requestID) {
		return ErrNotFoundClient
	}
	st := step{action: action, objType: ObjectRequest, objID: requestID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	if _, err := s.store.GetRequest(ctx, a.TenantID, requestID); err != nil {
		return s.mapped(ctx, a, st, err)
	}
	return nil
}

// mayView checks that a may see the request's media: a field worker's own
// open job, or the office roles that may read requests.
func (s *Service) mayView(ctx context.Context, a authz.Actor, requestID string) error {
	if authz.PropertyRole(a.Role) {
		_, _, err := s.fieldRequest(ctx, a, ActionMediaRead, requestID)
		return err
	}
	st := step{action: ActionMediaRead, objType: ObjectRequest, objID: requestID, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	return s.allow(ctx, a, st)
}

// media loads a media row by the upload's ref; anything else is not found.
func (s *Service) media(ctx context.Context, a authz.Actor, ref string) (property.Media, error) {
	if !ids.IsUUID(ref) || !ids.IsUUID(a.TenantID) {
		return property.Media{}, ErrNotFoundClient
	}
	m, err := s.store.GetMedia(ctx, a.TenantID, ref)
	if errors.Is(err, ErrNotFound) {
		return property.Media{}, ErrNotFoundClient
	}
	if err != nil {
		return property.Media{}, ErrInternal
	}
	return m, nil
}

// mayUpload is the core's check before an upload's first byte and again at
// its finish: the row must be unattached, of this kind, made by the same
// user, and the user must still be allowed to add to the request (a job
// closed in between refuses the file).
func (s *Service) mayUpload(kind property.MediaKind) func(ctx context.Context, a authz.Actor, ref string) error {
	return func(ctx context.Context, a authz.Actor, ref string) error {
		m, err := s.media(ctx, a, ref)
		if err != nil {
			return err
		}
		if m.Attached() || m.Kind != kind || m.CreatedBy != a.UserID {
			_ = s.record(ctx, a.TenantID, a.UserID, ActionMediaAttach, ObjectMedia, m.ID, OutcomeDenied)
			return ErrForbidden
		}
		return s.mayAddTo(ctx, a, ActionMediaAttach, m.RequestID)
	}
}

// mayRead is the core's check before serving a file.
func (s *Service) mayRead(ctx context.Context, a authz.Actor, ref string) error {
	m, err := s.media(ctx, a, ref)
	if err != nil {
		return err
	}
	if !m.Attached() || m.ErasedAt != nil {
		return ErrNotFoundClient
	}
	if err := s.mayView(ctx, a, m.RequestID); err != nil {
		return err
	}
	return s.record(ctx, a.TenantID, a.UserID, ActionMediaRead, ObjectMedia, m.ID, OutcomeAllowed)
}

// attached records a complete file on its media row: the core's upload id,
// the server's receive time, the size, the type and the SHA-256.
func (s *Service) attached(kind property.MediaKind) func(ctx context.Context, a authz.Actor, ref string, f uploads.File) error {
	return func(ctx context.Context, a authz.Actor, ref string, f uploads.File) error {
		m, err := s.media(ctx, a, ref)
		if err != nil {
			return err
		}
		st := step{action: ActionMediaAttach, objType: ObjectMedia, objID: m.ID}
		if m.Attached() || m.Kind != kind || m.CreatedBy != a.UserID || f.Module != UploadModule || f.Kind != uploadKindFor(kind) ||
			f.Ref != ref || f.TenantID != a.TenantID {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, m.ID, OutcomeDenied)
			return ErrForbidden
		}
		at := f.CreatedAt.UTC()
		if f.CreatedAt.IsZero() {
			at = s.now()
		}
		m.UploadID, m.SHA256, m.Size, m.ContentType, m.ReceivedAt = f.ID, f.SHA256, f.Size, f.ContentType, &at
		if m.Validate() != nil {
			return s.deny(ctx, a, st)
		}
		return s.commit(ctx, a, st, func() error { return s.store.AttachMedia(ctx, m) })
	}
}

// RequestMedia lists a request's complete photos and videos, oldest first,
// for the office roles that may read requests, or for the field worker on
// their own open job. Each carries the upload id the file is read by. The
// read is audited.
func (s *Service) RequestMedia(ctx context.Context, a authz.Actor, requestID string) ([]property.Media, error) {
	if !ids.IsUUID(requestID) {
		return nil, ErrNotFoundClient
	}
	if err := s.mayView(ctx, a, requestID); err != nil {
		return nil, err
	}
	all, err := s.store.ListMedia(ctx, a.TenantID, requestID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionMediaRead, ObjectRequest, requestID, OutcomeError)
		return nil, ErrInternal
	}
	out := make([]property.Media, 0, len(all))
	for _, m := range all {
		if m.Attached() && m.ErasedAt == nil {
			out = append(out, m)
		}
	}
	return out, s.record(ctx, a.TenantID, a.UserID, ActionMediaRead, ObjectRequest, requestID, OutcomeAllowed)
}
