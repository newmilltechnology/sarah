package property

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FieldError reports which field of a value failed validation. It names the
// field and never repeats the value.
type FieldError struct {
	Field string
}

func (e *FieldError) Error() string { return "property: invalid " + e.Field }

func fieldErr(name string) error { return &FieldError{Field: name} }

// IsFieldError reports whether err is a FieldError, and returns the field.
func IsFieldError(err error) (string, bool) {
	var fe *FieldError
	if errors.As(err, &fe) {
		return fe.Field, true
	}
	return "", false
}

// text reports whether s is clean text of min to max characters: valid
// UTF-8, no control characters, no leading or trailing space.
func text(s string, min, max int) bool {
	if !utf8.ValidString(s) || s != strings.TrimSpace(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// longText is text that may hold line breaks (\n only).
func longText(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' {
			return false
		}
	}
	return true
}

// isDate reports whether t is a calendar date: midnight UTC.
func isDate(t time.Time) bool {
	return !t.IsZero() && t.Location() == time.UTC && t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
}
