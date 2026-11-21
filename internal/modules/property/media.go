package property

import (
	"math"
	"regexp"
	"time"

	"newmill-platform/internal/ids"
)

// MediaKind is a photo or a short video.
type MediaKind string

// The media kinds.
const (
	Photo MediaKind = "photo"
	Video MediaKind = "video"
)

// Phase says when a picture was taken: before the repair, after it, or at
// another time.
type Phase string

// The phases.
const (
	Before     Phase = "before"
	After      Phase = "after"
	OtherPhase Phase = "other"
)

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Location is where the phone said it was. It is the phone's word, not a
// proof.
type Location struct {
	Latitude, Longitude float64
	AccuracyM           float64 // metres, 0 when the phone gave none
}

func (l *Location) valid() bool {
	if l == nil {
		return true
	}
	for _, f := range []float64{l.Latitude, l.Longitude, l.AccuracyM} {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return l.Latitude >= -90 && l.Latitude <= 90 && l.Longitude >= -180 && l.Longitude <= 180 && l.AccuracyM >= 0 && l.AccuracyM <= 100000
}

// Media is one photo or video of a maintenance request. P1: it can show a
// resident's home. It is made before the upload and attached once the file
// is complete: UploadID, SHA256, Size, ContentType and ReceivedAt are all
// set together.
type Media struct {
	ID          string // uuid; the upload's ref
	TenantID    string // uuid
	RequestID   string // uuid
	Kind        MediaKind
	Phase       Phase
	Location    *Location // as the phone gave it; nil when it gave none
	UploadID    string    // the core upload's id once attached
	SHA256      string    // lower-case hex
	Size        int64
	ContentType string
	ReceivedAt  *time.Time // the server's time when the file was complete
	CreatedBy   string     // uuid
	Synthetic   bool
	CreatedAt   time.Time
	ErasedAt    *time.Time // set when the file was erased
}

// Attached reports whether the file is complete and stored.
func (m Media) Attached() bool { return m.UploadID != "" }

// Validate checks m. Its error names the field, never its value.
func (m Media) Validate() error {
	attached := m.UploadID != ""
	switch {
	case !ids.IsUUID(m.ID):
		return fieldErr("id")
	case !ids.IsUUID(m.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(m.RequestID):
		return fieldErr("request_id")
	case m.Kind != Photo && m.Kind != Video:
		return fieldErr("kind")
	case m.Phase != Before && m.Phase != After && m.Phase != OtherPhase:
		return fieldErr("phase")
	case !m.Location.valid():
		return fieldErr("location")
	case attached && !ids.IsUUID(m.UploadID):
		return fieldErr("upload_id")
	case attached != sha256RE.MatchString(m.SHA256):
		return fieldErr("sha256")
	case attached != (m.Size > 0):
		return fieldErr("size")
	case attached != (m.ContentType != ""):
		return fieldErr("content_type")
	case attached != (m.ReceivedAt != nil):
		return fieldErr("received_at")
	case !ids.IsUUID(m.CreatedBy):
		return fieldErr("created_by")
	case !m.Synthetic:
		return fieldErr("synthetic")
	case m.CreatedAt.IsZero():
		return fieldErr("created_at")
	case m.ErasedAt != nil && !attached:
		return fieldErr("erased_at")
	}
	return nil
}
