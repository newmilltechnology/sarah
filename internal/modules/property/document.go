package property

import (
	"encoding/hex"
	"time"

	"newmill-platform/internal/ids"
)

// DocKind is what a document is.
type DocKind string

// The kinds of document.
const (
	LeaseDoc      DocKind = "lease"
	NoticeDoc     DocKind = "notice"
	InspectionDoc DocKind = "inspection"
	OtherDoc      DocKind = "other"
)

func (k DocKind) valid() bool {
	switch k {
	case LeaseDoc, NoticeDoc, InspectionDoc, OtherDoc:
		return true
	}
	return false
}

// OwnerType is the kind of record a document is filed under.
type OwnerType string

// The record kinds a document can belong to.
const (
	OwnerProperty OwnerType = "property"
	OwnerUnit     OwnerType = "unit"
	OwnerLease    OwnerType = "lease"
	OwnerResident OwnerType = "resident"
)

func (o OwnerType) valid() bool {
	switch o {
	case OwnerProperty, OwnerUnit, OwnerLease, OwnerResident:
		return true
	}
	return false
}

// MaxDocumentBytes is the largest document sent whole: 5 MiB.
const MaxDocumentBytes = 5 << 20

// MaxUploadedDocumentBytes is the largest document sent over the core's
// upload path, such as a signed lease scanned to one PDF: 50 MiB.
const MaxUploadedDocumentBytes = 50 << 20

// UploadTypes are the file types a document sent over the upload path may
// have.
var UploadTypes = []string{"application/pdf", "image/jpeg", "image/png"}

// contentTypes are the only file types accepted.
var contentTypes = map[string]bool{
	"application/pdf": true,
	"image/png":       true,
	"image/jpeg":      true,
	"text/plain":      true,
}

// ContentTypeAllowed reports whether ct may be stored.
func ContentTypeAllowed(ct string) bool { return contentTypes[ct] }

// Document is a file filed under a property, unit, lease or resident. P1:
// a lease or notice names people. The bytes are kept apart, encrypted with
// the core's field key; this type holds what describes them.
type Document struct {
	ID          string // uuid
	TenantID    string // uuid
	OwnerType   OwnerType
	OwnerID     string // uuid
	Title       string // 1 to 200 characters
	Kind        DocKind
	ContentType string
	Size        int64  // bytes, 1 to MaxDocumentBytes
	SHA256      string // lower-case hex of the plain bytes
	Synthetic   bool
	CreatedAt   time.Time
	ErasedAt    *time.Time // set when its bytes were erased
	// ByUpload is a document whose bytes come over the core's upload path
	// rather than with it; UploadID is that upload once it is complete.
	ByUpload  bool
	UploadID  string // uuid, or empty
	CreatedBy string // user uuid, or empty
}

// Pending reports whether d waits for its upload.
func (d Document) Pending() bool { return d.ByUpload && d.UploadID == "" && d.ErasedAt == nil }

// ErasedTitle replaces an erased document's title, which may hold a name.
const ErasedTitle = "Erased document"

// Erase returns d with its title and hash overwritten, erased at at. The
// store drops the sealed bytes.
func (d Document) Erase(at time.Time) Document {
	d.Title, d.SHA256, d.ErasedAt = ErasedTitle, "", &at
	return d
}

// Validate checks d. Its error names the field, never its value.
func (d Document) Validate() error {
	sum, err := hex.DecodeString(d.SHA256)
	switch {
	case !ids.IsUUID(d.ID):
		return fieldErr("id")
	case !ids.IsUUID(d.TenantID):
		return fieldErr("tenant_id")
	case !d.OwnerType.valid():
		return fieldErr("owner_type")
	case !ids.IsUUID(d.OwnerID):
		return fieldErr("owner_id")
	case !text(d.Title, 1, 200):
		return fieldErr("title")
	case !d.Kind.valid():
		return fieldErr("kind")
	case !ContentTypeAllowed(d.ContentType):
		return fieldErr("content_type")
	case d.Size < 1 || (!d.ByUpload && d.Size > MaxDocumentBytes) || d.Size > MaxUploadedDocumentBytes:
		return fieldErr("size")
	case d.ByUpload && !uploadType(d.ContentType):
		return fieldErr("content_type")
	case d.UploadID != "" && (!d.ByUpload || !ids.IsUUID(d.UploadID)):
		return fieldErr("upload_id")
	case d.CreatedBy != "" && !ids.IsUUID(d.CreatedBy):
		return fieldErr("created_by")
	case d.ErasedAt != nil && (d.Title != ErasedTitle || d.SHA256 != ""):
		return fieldErr("erased_at")
	case d.ErasedAt == nil && (err != nil || len(sum) != 32 || hex.EncodeToString(sum) != d.SHA256):
		return fieldErr("sha256")
	case !d.Synthetic:
		return fieldErr("synthetic")
	case d.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

func uploadType(ct string) bool {
	for _, t := range UploadTypes {
		if t == ct {
			return true
		}
	}
	return false
}
