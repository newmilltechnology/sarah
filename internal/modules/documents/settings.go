package documents

import (
	"context"
	"strconv"
	"strings"

	"newmill-platform/internal/settings"
	"newmill-platform/internal/uploads"
)

// The keys of the documents settings. The core stores, locks and audits the
// values; this module only declares and reads them.
const (
	KeyMaxBytes = "documents.max_bytes"
	KeyTypes    = "documents.types"
)

// DefaultMaxBytes is the largest document a business that has set nothing
// takes: 50 MiB.
const DefaultMaxBytes = 50 << 20

// DefaultTypes are the content types a business that has set nothing
// takes.
var DefaultTypes = []string{"application/pdf", "image/jpeg", "image/png"}

// Settings declares the documents settings for the core's Settings page.
// There is no on/off switch: a build carries the module or does not.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyMaxBytes, Label: "Largest document (bytes)", Kind: settings.Int,
			Default: strconv.Itoa(DefaultMaxBytes), Min: 1, Max: uploads.MaxFile,
			Help: "The largest file, in bytes, a document may be."},
		{Key: KeyTypes, Label: "Document types", Kind: settings.Text, Default: strings.Join(DefaultTypes, ","),
			Help: "The file types documents may be, separated by commas. Known types: " + strings.Join(uploads.KnownTypes, ", ") + "."},
	}
}

// Limits are one business's document limits.
type Limits struct {
	MaxBytes int64
	Types    []string
}

// Allows reports whether a file of size bytes and contentType is within l.
func (l Limits) Allows(contentType string, size int64) bool {
	if size < 1 || size > l.MaxBytes {
		return false
	}
	for _, t := range l.Types {
		if t == contentType {
			return true
		}
	}
	return false
}

// SettingsReader reads one business's setting; *settings.Settings is one.
type SettingsReader interface {
	Get(ctx context.Context, tenantID, key string) (string, error)
}

// ParseTypes reads a documents.types value: known types only, in the
// order given, without repeats. A value with no known type gives none.
func ParseTypes(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(v, ",") {
		t = strings.TrimSpace(t)
		if knownType(t) && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// LoadLimits reads a business's limits from the core's settings. A read
// that fails is an error; the caller refuses.
func LoadLimits(ctx context.Context, s SettingsReader, tenantID string) (Limits, error) {
	l := Limits{MaxBytes: DefaultMaxBytes, Types: append([]string(nil), DefaultTypes...)}
	if s == nil {
		return l, nil
	}
	v, err := s.Get(ctx, tenantID, KeyMaxBytes)
	if err != nil {
		return Limits{}, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > uploads.MaxFile {
		return Limits{}, settings.ErrInvalid
	}
	l.MaxBytes = n
	v, err = s.Get(ctx, tenantID, KeyTypes)
	if err != nil {
		return Limits{}, err
	}
	l.Types = ParseTypes(v)
	return l, nil
}

func knownType(t string) bool {
	for _, k := range uploads.KnownTypes {
		if k == t {
			return true
		}
	}
	return false
}
