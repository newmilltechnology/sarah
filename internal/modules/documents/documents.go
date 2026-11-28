// Package documents is the neutral documents base module: files filed
// under any record of any module that registers an owner type. A file's
// bytes go through the core's upload path (internal/uploads), sealed with
// the field key; this package keeps each document's metadata, decides who
// may add, read and erase, and audits every step with ids only.
//
// Nothing here knows an industry. A module that owns records registers an
// Owner: its type, its data class, and its own rules for whether a record
// exists and who may read or write it. A reference to another module's
// record is an id checked through that module's Owner, never a foreign key.
//
// A document is pending from Start until its upload is complete, ready
// after, and erased once an administrator erases it: the row stays, with
// its title replaced, and the file's bytes are removed for good.
//
// Every record is synthetic until real data is allowed: Validate refuses a
// record whose Synthetic flag is false.
package documents

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
)

// Names the module is known by.
const (
	// Name is the module's id, its upload module and its audit prefix.
	Name = "documents"
	// ServiceName is the name the module publishes its *Service under.
	ServiceName = "documents"
	// UploadKind is the upload kind of a document's file.
	UploadKind = "file"
	// JobName is the system job the module seals and erases files as.
	JobName = "documents"
)

// ErasedTitle is an erased document's title.
const ErasedTitle = "Erased document"

// Status is where a document stands.
type Status string

// The statuses.
const (
	Pending Status = "pending" // started; its file is not yet complete
	Ready   Status = "ready"   // its file is complete
	Erased  Status = "erased"  // erased by an administrator
)

// Document is one file's metadata. Its data class is its owner type's
// class. The bytes live in the core's upload folder under UploadID.
type Document struct {
	ID          string // uuid; the upload's ref
	TenantID    string // uuid
	OwnerType   string // a registered owner type, such as "tasks.item"
	OwnerID     string // that owner's record id
	Title       string // 1 to 200 characters
	ContentType string // one of uploads.KnownTypes
	Size        int64  // bytes, 1 or more
	SHA256      string // lower-case hex
	UploadID    string // uuid once the file is complete, else ""
	CreatedBy   string // uuid of the staff user
	CreatedAt   time.Time
	// Exactly one of ErasedBy and ErasedByJob is set when erased: the
	// administrator's uuid, or the name of the system job (EraseOwned).
	ErasedBy    string
	ErasedByJob string
	ErasedAt    *time.Time // set exactly when erased
	// FileErasedAt is when the core erased every upload of the document,
	// in flight or complete (uploads.Service.EraseRef); only once erased.
	FileErasedAt *time.Time
	Synthetic    bool
}

// Status is the document's status.
func (d Document) Status() Status {
	switch {
	case d.ErasedAt != nil:
		return Erased
	case d.UploadID != "":
		return Ready
	}
	return Pending
}

// FieldError names the field a value was refused for, never the value.
type FieldError struct{ Field string }

func (e *FieldError) Error() string { return "documents: invalid " + e.Field }

func fieldErr(f string) error { return &FieldError{Field: f} }

// IsFieldError reports whether err is a FieldError, and its field.
func IsFieldError(err error) (string, bool) {
	var fe *FieldError
	if errors.As(err, &fe) {
		return fe.Field, true
	}
	return "", false
}

var (
	ownerTypeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30})?$`)
	ownerIDRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	shaRE       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// jobRE is a system job name as the table keeps it.
	jobRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	// moduleRE is a module name, as internal/module checks it.
	moduleRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
)

// ValidOwnerType reports whether s is a well-formed owner type, such as
// "customer" or "tasks.item".
func ValidOwnerType(s string) bool { return ownerTypeRE.MatchString(s) }

// ValidOwnerID reports whether s is a well-formed owner id; the table
// checks the same pattern.
func ValidOwnerID(s string) bool { return ownerIDRE.MatchString(s) }

// ValidTitle reports whether s is a title: valid UTF-8, 1 to 200
// characters, not blank, no control characters.
func ValidTitle(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	n := utf8.RuneCountInString(s)
	return n >= 1 && n <= 200
}

// Validate checks d. Its error names the field, never its value.
func (d Document) Validate() error {
	switch {
	case !ids.IsUUID(d.ID):
		return fieldErr("id")
	case !ids.IsUUID(d.TenantID):
		return fieldErr("tenant_id")
	case !ValidOwnerType(d.OwnerType):
		return fieldErr("owner_type")
	case !ValidOwnerID(d.OwnerID):
		return fieldErr("owner_id")
	case !ValidTitle(d.Title):
		return fieldErr("title")
	case !knownType(d.ContentType):
		return fieldErr("content_type")
	case d.Size < 1:
		return fieldErr("size")
	case !shaRE.MatchString(d.SHA256):
		return fieldErr("sha256")
	case d.UploadID != "" && !ids.IsUUID(d.UploadID):
		return fieldErr("upload_id")
	case !ids.IsUUID(d.CreatedBy):
		return fieldErr("created_by")
	case d.CreatedAt.IsZero():
		return fieldErr("created_at")
	case (d.ErasedAt == nil) != (d.ErasedBy == "" && d.ErasedByJob == ""), d.ErasedBy != "" && d.ErasedByJob != "":
		return fieldErr("erased_by")
	case d.ErasedBy != "" && !ids.IsUUID(d.ErasedBy):
		return fieldErr("erased_by")
	case d.ErasedByJob != "" && !jobRE.MatchString(d.ErasedByJob):
		return fieldErr("erased_by_job")
	case d.FileErasedAt != nil && d.ErasedAt == nil:
		return fieldErr("file_erased_at")
	case d.ErasedAt != nil && d.Title != ErasedTitle:
		return fieldErr("title")
	case !d.Synthetic:
		return fieldErr("synthetic")
	}
	return nil
}
