package portal

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Field kinds.
const (
	KindText     = "text"
	KindLongText = "longtext"
	KindDate     = "date"
	KindChoice   = "choice"
	KindYesNo    = "yesno"
)

// Answer values of a yesno field.
const (
	Yes = "yes"
	No  = "no"
)

// DateLayout is the form of a date answer.
const DateLayout = "2006-01-02"

// Limits on a form definition and its answers, in runes.
const (
	MaxFormNameRunes  = 200
	MaxFields         = 100
	MaxLabelRunes     = 500
	MaxOptions        = 50
	MaxOptionRunes    = 200
	MaxTextRunes      = 500
	MaxLongTextRunes  = 10000
	MaxFormVersion    = 1000000
	maxFieldKeyLength = 63
)

var fieldKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// FormField is one question of a form. Class is the phiguard class of its
// answer; an answer from a client is never below P1, so a zero (P0) class
// becomes P2, the default.
type FormField struct {
	Key      string         `json:"key"`
	Label    string         `json:"label"`
	Kind     string         `json:"kind"`
	Required bool           `json:"required"`
	Options  []string       `json:"options,omitempty"`
	Class    phiguard.Class `json:"class"`
}

// Form is one version of a clinic's form. A saved version never changes; a
// change is a new version.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Form struct {
	ID        string
	TenantID  string
	Name      string
	Version   int
	Fields    []FormField
	CreatedAt time.Time
	Synthetic bool
}

// String shows ids only.
func (f Form) String() string { return fmt.Sprintf("Form{ID:%s, TenantID:%s}", f.ID, f.TenantID) }

// LogValue shows ids only.
func (f Form) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", f.ID), slog.String("tenant_id", f.TenantID))
}

// Field returns the field with key, and whether there is one.
func (f Form) Field(key string) (FormField, bool) {
	for _, fd := range f.Fields {
		if fd.Key == key {
			return fd, true
		}
	}
	return FormField{}, false
}

// CheckForm refuses a bad form definition and returns it with its text
// trimmed, zero classes set to P2 and CreatedAt in UTC whole microseconds.
// The caller's slices are not shared with the result.
func CheckForm(f Form) (Form, error) {
	if !ids.IsUUID(f.ID) || !ids.IsUUID(f.TenantID) {
		return Form{}, ErrInvalid
	}
	f.Name = strings.TrimSpace(f.Name)
	if !okText(f.Name, MaxFormNameRunes) {
		return Form{}, ErrInvalid
	}
	if f.Version < 1 || f.Version > MaxFormVersion || f.CreatedAt.IsZero() {
		return Form{}, ErrInvalid
	}
	if len(f.Fields) == 0 || len(f.Fields) > MaxFields {
		return Form{}, ErrInvalid
	}
	fields := make([]FormField, len(f.Fields))
	seen := make(map[string]bool, len(f.Fields))
	for i, fd := range f.Fields {
		if len(fd.Key) > maxFieldKeyLength || !fieldKeyRE.MatchString(fd.Key) || seen[fd.Key] {
			return Form{}, ErrInvalid
		}
		seen[fd.Key] = true
		fd.Label = strings.TrimSpace(fd.Label)
		if !okText(fd.Label, MaxLabelRunes) {
			return Form{}, ErrInvalid
		}
		switch fd.Kind {
		case KindText, KindLongText, KindDate, KindYesNo:
			if len(fd.Options) != 0 {
				return Form{}, ErrInvalid
			}
			fd.Options = nil
		case KindChoice:
			if len(fd.Options) == 0 || len(fd.Options) > MaxOptions {
				return Form{}, ErrInvalid
			}
			opts := make([]string, len(fd.Options))
			seenOpt := make(map[string]bool, len(fd.Options))
			for j, o := range fd.Options {
				o = strings.TrimSpace(o)
				if !okText(o, MaxOptionRunes) || seenOpt[o] {
					return Form{}, ErrInvalid
				}
				seenOpt[o] = true
				opts[j] = o
			}
			fd.Options = opts
		default:
			return Form{}, ErrInvalid
		}
		switch fd.Class {
		case phiguard.P0:
			fd.Class = phiguard.P2
		case phiguard.P1, phiguard.P2, phiguard.P3:
		default:
			return Form{}, ErrInvalid
		}
		fields[i] = fd
	}
	f.Fields = fields
	f.CreatedAt = micro(f.CreatedAt)
	return f, nil
}

// okText reports whether s is non-empty, valid UTF-8, at most max runes and
// free of control characters other than none at all.
func okText(s string, max int) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Answers maps a field key to its answer. Date answers are DateLayout, yesno
// answers Yes or No, choice answers one of the field's options.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Answers map[string]string

// String never shows an answer.
func (a Answers) String() string { return fmt.Sprintf("Answers{%d}", len(a)) }

// GoString never shows an answer.
func (a Answers) GoString() string { return a.String() }

// LogValue never shows an answer.
func (a Answers) LogValue() slog.Value { return slog.IntValue(len(a)) }

// Problems a submission's answers can have, reported by AnswerError.
const (
	ProblemUnknownKey = "unknown_key"
	ProblemRequired   = "required"
	ProblemTooLong    = "too_long"
	ProblemBadText    = "bad_text"
	ProblemBadDate    = "bad_date"
	ProblemBadChoice  = "bad_choice"
	ProblemBadYesNo   = "bad_yesno"
)

// AnswerError says which field's answer was refused and why. It carries the
// field key, which is form configuration, and never the answer.
type AnswerError struct {
	Key     string
	Problem string
}

func (e *AnswerError) Error() string { return "portal: answer to " + e.Key + ": " + e.Problem }

// Unwrap makes every AnswerError an ErrInvalid.
func (e *AnswerError) Unwrap() error { return ErrInvalid }

// Validate checks answers against the form and returns them trimmed, with
// empty optional answers dropped. Unknown keys, missing required answers,
// choices not among the options, bad dates and yes/no values, invalid UTF-8,
// control characters (other than line breaks and tabs in long text) and
// answers over the length limits are refused with an *AnswerError. The
// first problem found, in the form's field order, is reported; unknown keys
// are reported first.
func (f Form) Validate(answers Answers) (Answers, error) {
	for key := range answers {
		if _, ok := f.Field(key); !ok {
			return nil, &AnswerError{Key: safeKey(key), Problem: ProblemUnknownKey}
		}
	}
	out := make(Answers, len(answers))
	for _, fd := range f.Fields {
		v := strings.TrimSpace(answers[fd.Key])
		if v == "" {
			if fd.Required {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemRequired}
			}
			continue
		}
		if !utf8.ValidString(v) {
			return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadText}
		}
		switch fd.Kind {
		case KindText:
			if utf8.RuneCountInString(v) > MaxTextRunes {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemTooLong}
			}
			if hasControl(v, false) {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadText}
			}
		case KindLongText:
			if utf8.RuneCountInString(v) > MaxLongTextRunes {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemTooLong}
			}
			if hasControl(v, true) {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadText}
			}
		case KindDate:
			d, err := time.Parse(DateLayout, v)
			if err != nil || d.Format(DateLayout) != v {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadDate}
			}
		case KindChoice:
			found := false
			for _, o := range fd.Options {
				if o == v {
					found = true
					break
				}
			}
			if !found {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadChoice}
			}
		case KindYesNo:
			if v != Yes && v != No {
				return nil, &AnswerError{Key: fd.Key, Problem: ProblemBadYesNo}
			}
		default:
			return nil, ErrInvalid
		}
		out[fd.Key] = v
	}
	return out, nil
}

// hasControl reports a control character in s; long text may hold line
// breaks and tabs.
func hasControl(s string, long bool) bool {
	for _, r := range s {
		if long && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// safeKey returns key when it has the shape of a field key, else a marker:
// an unknown key comes from the client and may be anything.
func safeKey(key string) string {
	if len(key) <= maxFieldKeyLength && fieldKeyRE.MatchString(key) {
		return key
	}
	return "?"
}
