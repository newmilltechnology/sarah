package tasks

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// FieldError names the field a value was refused for, never the value.
type FieldError struct{ Field string }

func (e *FieldError) Error() string { return "tasks: invalid " + e.Field }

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
	categoryRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	e164RE      = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
)

// ValidOwnerType reports whether s is a well-formed owner type, such as
// "customer" or "property.unit".
func ValidOwnerType(s string) bool { return ownerTypeRE.MatchString(s) }

// ValidOwnerID reports whether s is a well-formed owner id.
func ValidOwnerID(s string) bool { return ownerIDRE.MatchString(s) }

// ValidCategory reports whether s is a well-formed category value.
func ValidCategory(s string) bool { return categoryRE.MatchString(s) }

// text reports whether s is valid UTF-8 with no control characters other
// than newline and tab, between min and max characters, and not blank when
// min is above zero.
func text(s string, min, max int) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f {
			return false
		}
	}
	if min > 0 && strings.TrimSpace(s) == "" {
		return false
	}
	n := utf8.RuneCountInString(s)
	return n >= min && n <= max
}

func email(s string) bool {
	return text(s, 3, 254) && strings.Count(s, "@") == 1 && !strings.ContainsAny(s, " \n\t")
}
