// Package uploads is the core's file upload path for modules (Nicky,
// 2026-11-20: the property build's maintenance tech sends photos, short
// videos and scanned PDFs from a phone). A module opts in by declaring a
// Kind; the core takes the file in 1 MiB chunks, so a phone on a weak
// connection can resume, seals every chunk with the field key on disk,
// checks the size, the type and the SHA-256 the phone declared, and audits
// every step with ids and sizes only. The module decides who may upload and
// read, and is told when a file is complete.
//
// A file's bytes never reach a log, an audit row or an error.
package uploads

import (
	"bytes"
	"context"
	"regexp"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

const (
	// ChunkBytes is the size of every chunk but the last.
	ChunkBytes = 1 << 20
	// MaxFile is the largest file any Kind may allow.
	MaxFile = 512 << 20
	// StaleAfter is how long an unfinished upload is kept.
	StaleAfter = 24 * time.Hour
)

// KnownTypes are the content types a Kind may allow.
var KnownTypes = []string{"image/jpeg", "image/png", "image/heic", "video/mp4", "video/quicktime", "application/pdf"}

// Kind is one sort of file a module takes.
type Kind struct {
	Module   string   // "property"
	Name     string   // "request_photo"
	MaxBytes int64    // at most MaxFile
	Types    []string // from KnownTypes
	// MayUpload runs before any byte is accepted, and again at Finish.
	MayUpload func(ctx context.Context, a authz.Actor, ref string) error
	// MayRead runs before any byte is served.
	MayRead func(ctx context.Context, a authz.Actor, ref string) error
	// Attached runs once the file is complete and checked.
	Attached func(ctx context.Context, a authz.Actor, ref string, f File) error
}

// File is a stored upload's metadata. SHA256 is lower-case hex.
type File struct {
	ID, TenantID, Module, Kind, Ref, ContentType, SHA256, CreatedBy string
	Size                                                            int64
	CreatedAt                                                       time.Time
	Synthetic                                                       bool
}

// Chunks is how many chunks a file of size bytes has.
func Chunks(size int64) int {
	if size <= 0 {
		return 0
	}
	return int((size + ChunkBytes - 1) / ChunkBytes)
}

// chunkLen is the length chunk n of a file of size bytes must have.
func chunkLen(size int64, n int) int {
	last := Chunks(size) - 1
	if n < last {
		return ChunkBytes
	}
	return int(size - int64(last)*ChunkBytes)
}

var (
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	refRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	shaRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Errors. Each is a *phiguard.ClientError: its text is a code only.
var (
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrTooLarge  error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrType      error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrMismatch  error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrOrder     error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	// ErrBadKind is returned by Register for a malformed or repeated Kind.
	ErrBadKind error = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

func knownType(t string) bool {
	for _, k := range KnownTypes {
		if k == t {
			return true
		}
	}
	return false
}

func (k Kind) allows(t string) bool {
	for _, x := range k.Types {
		if x == t {
			return true
		}
	}
	return false
}

func (k Kind) valid() bool {
	if !nameRE.MatchString(k.Module) || !nameRE.MatchString(k.Name) || k.MaxBytes <= 0 || k.MaxBytes > MaxFile ||
		len(k.Types) == 0 || k.MayUpload == nil || k.MayRead == nil || k.Attached == nil {
		return false
	}
	for _, t := range k.Types {
		if !knownType(t) {
			return false
		}
	}
	return true
}

// Sniff reports whether head, the start of a file, looks like contentType.
// It is a second check after the declared type, not a parser.
func Sniff(contentType string, head []byte) bool {
	switch contentType {
	case "image/jpeg":
		return bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF})
	case "image/png":
		return bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'})
	case "application/pdf":
		return bytes.HasPrefix(head, []byte("%PDF-"))
	case "video/mp4", "video/quicktime", "image/heic":
		if len(head) < 12 || string(head[4:8]) != "ftyp" {
			return false
		}
		brand := string(head[8:12])
		switch contentType {
		case "image/heic":
			return brand == "heic" || brand == "heix" || brand == "mif1" || brand == "msf1" || brand == "hevc"
		case "video/quicktime":
			return brand == "qt  "
		default:
			return brand != "qt  " && brand != "heic" && brand != "heix" && brand != "mif1" && brand != "msf1"
		}
	}
	return false
}
