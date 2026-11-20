// Package x12 is the small, standard-library-only ASC X12 toolkit the Claims
// module uses: separators, a segment writer that builds an interchange
// (ISA/GS/ST ... SE/GE/IEA) with correct counts and control numbers, a parser
// that reads one back and checks its envelope, and money as integer cents.
//
// Errors carry a code and a segment position, never element content, so an
// error is safe to log and to show: an X12 file holds PHI.
package x12

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Code is a coarse category of an X12 error.
type Code string

// The error codes this package returns.
const (
	CodeSeparators    Code = "separators"      // separators unusable or repeated
	CodeContent       Code = "element_content" // an element holds a separator or a bad character
	CodeEnvelope      Code = "envelope"        // ISA/GS/ST/SE/GE/IEA missing or out of order
	CodeControlNumber Code = "control_number"  // a trailer's control number does not match its header
	CodeCount         Code = "segment_count"   // a trailer's count does not match
	CodeSyntax        Code = "syntax"          // a segment or element is malformed
	CodeUnsupported   Code = "unsupported"     // a transaction or version this module does not read
)

// Error is an X12 error: a code and the 1-based index of the segment where it
// was found, zero when it is about the whole interchange. It never holds
// element content.
type Error struct {
	Code    Code
	Segment int
}

func (e *Error) Error() string {
	if e.Segment > 0 {
		return fmt.Sprintf("x12: %s at segment %d", e.Code, e.Segment)
	}
	return "x12: " + string(e.Code)
}

// Errf returns an *Error.
func Errf(code Code, segment int) error { return &Error{Code: code, Segment: segment} }

// CodeOf returns the Code of err when it is or wraps an *Error, and "" when
// it does not.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Separators are the four delimiters of an interchange.
type Separators struct {
	Element    byte
	Component  byte
	Repetition byte
	Segment    byte
}

// DefaultSeparators are the common choice: * : ^ ~.
var DefaultSeparators = Separators{Element: '*', Component: ':', Repetition: '^', Segment: '~'}

// Validate reports whether the four separators are distinct and none is a
// letter, a digit, a space or a control character other than a line break
// for the segment terminator.
func (s Separators) Validate() error {
	all := []byte{s.Element, s.Component, s.Repetition, s.Segment}
	for i, c := range all {
		if isAlnum(c) || c == ' ' || (c < 0x20 && !(i == 3 && (c == '\n' || c == '\r'))) || c > 0x7e {
			return Errf(CodeSeparators, 0)
		}
		for j := 0; j < i; j++ {
			if all[j] == c {
				return Errf(CodeSeparators, 0)
			}
		}
	}
	return nil
}

func (s Separators) has(c byte) bool {
	return c == s.Element || c == s.Component || c == s.Repetition || c == s.Segment
}

func isAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// Segment is one parsed segment: its id at index 0, then its elements.
type Segment []string

// ID returns the segment id.
func (s Segment) ID() string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// El returns element n (1-based), or "" when the segment has fewer.
func (s Segment) El(n int) string {
	if n < len(s) {
		return s[n]
	}
	return ""
}

// FormatCents renders integer cents as an X12 decimal amount: no trailing
// zeros after the point, no point for whole dollars, a leading minus when
// negative. 15000 is "150", 2550 is "25.5", 1 is "0.01".
func FormatCents(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole, frac := cents/100, cents%100
	s := strconv.FormatInt(whole, 10)
	switch {
	case frac == 0:
	case frac%10 == 0:
		s += "." + strconv.FormatInt(frac/10, 10)
	default:
		s += fmt.Sprintf(".%02d", frac)
	}
	if neg {
		s = "-" + s
	}
	return s
}

// ParseCents reads an X12 decimal amount into integer cents. It accepts an
// optional leading minus, digits, and at most two digits after a point. It
// never goes through a float.
func ParseCents(s string) (int64, bool) {
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	whole, frac, hasPoint := strings.Cut(s, ".")
	if whole == "" && frac == "" {
		return 0, false
	}
	if len(frac) > 2 || (hasPoint && frac == "") || len(whole) > 15 {
		return 0, false
	}
	for _, part := range []string{whole, frac} {
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return 0, false
			}
		}
	}
	var w, f int64
	if whole != "" {
		w, _ = strconv.ParseInt(whole, 10, 64)
	}
	if frac != "" {
		f, _ = strconv.ParseInt(frac, 10, 64)
		if len(frac) == 1 {
			f *= 10
		}
	}
	v := w*100 + f
	if neg {
		v = -v
	}
	return v, true
}
