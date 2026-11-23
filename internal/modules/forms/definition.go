package forms

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/phiguard"
)

// Field kinds. The first five match the portal's intake fields, so intake
// can move onto this module unchanged; info is a paragraph with no answer.
const (
	KindText     = "text"
	KindLongText = "longtext"
	KindDate     = "date"
	KindChoice   = "choice"
	KindYesNo    = "yesno"
	KindInfo     = "info"
)

// Signature modes of a template.
const (
	SignatureNone      = "none"
	SignatureOneSigner = "one_signer"
)

// Answer values of a yesno field.
const (
	Yes = "yes"
	No  = "no"
)

// DateLayout is the form of a date answer.
const DateLayout = "2006-01-02"

// Limits on a definition and its answers, in runes.
const (
	MaxNameRunes      = 200
	MaxFields         = 100
	MaxLabelRunes     = 500
	MaxInfoRunes      = 4000
	MaxOptions        = 50
	MaxOptionRunes    = 200
	MaxTextRunes      = 500
	MaxLongTextRunes  = 10000
	MaxStatementRunes = 1000
	MaxVersion        = 1000000
	maxFieldKeyLength = 63
)

var fieldKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Field is one item of a form. Class is the phiguard class of its answer;
// an answer about a person is never below P1, so a zero (P0) class becomes
// P1. An info field has Text and no answer, class or options.
type Field struct {
	Key      string         `json:"key"`
	Label    string         `json:"label"`
	Kind     string         `json:"kind"`
	Required bool           `json:"required,omitempty"`
	Options  []string       `json:"options,omitempty"`
	Class    phiguard.Class `json:"class,omitempty"`
	Text     string         `json:"text,omitempty"`
}

// Definition is what a template's draft holds and a version freezes.
type Definition struct {
	Fields    []Field `json:"fields"`
	Signature string  `json:"signature"`
	Statement string  `json:"statement,omitempty"`
}

// Field returns the field with key, and whether there is one.
func (d Definition) Field(key string) (Field, bool) {
	for _, f := range d.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// Class is the highest class of the definition's answered fields: the class
// of a response to it. A definition with no answered field is P1.
func (d Definition) Class() phiguard.Class {
	c := phiguard.P1
	for _, f := range d.Fields {
		if f.Kind != KindInfo && f.Class > c {
			c = f.Class
		}
	}
	return c
}

// CheckName trims and checks a template name.
func CheckName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !okText(name, MaxNameRunes) {
		return "", ErrInvalid
	}
	return name, nil
}

// CheckDefinition refuses a bad definition and returns it with its text
// trimmed and zero classes set to P1. The caller's slices are not shared
// with the result. A definition needs at least one answered field.
func CheckDefinition(d Definition) (Definition, error) {
	if len(d.Fields) == 0 || len(d.Fields) > MaxFields {
		return Definition{}, ErrInvalid
	}
	out := Definition{Fields: make([]Field, len(d.Fields)), Signature: d.Signature}
	seen := make(map[string]bool, len(d.Fields))
	answered := 0
	for i, f := range d.Fields {
		if len(f.Key) > maxFieldKeyLength || !fieldKeyRE.MatchString(f.Key) || seen[f.Key] {
			return Definition{}, ErrInvalid
		}
		seen[f.Key] = true
		f.Label = strings.TrimSpace(f.Label)
		if !okText(f.Label, MaxLabelRunes) {
			return Definition{}, ErrInvalid
		}
		switch f.Kind {
		case KindInfo:
			f.Text = strings.TrimSpace(f.Text)
			if !okLongText(f.Text, MaxInfoRunes) || f.Required || len(f.Options) != 0 || f.Class != phiguard.P0 {
				return Definition{}, ErrInvalid
			}
			f.Options = nil
		case KindText, KindLongText, KindDate, KindYesNo, KindChoice:
			if f.Text != "" {
				return Definition{}, ErrInvalid
			}
			if f.Kind == KindChoice {
				opts, err := checkOptions(f.Options)
				if err != nil {
					return Definition{}, err
				}
				f.Options = opts
			} else {
				if len(f.Options) != 0 {
					return Definition{}, ErrInvalid
				}
				f.Options = nil
			}
			switch f.Class {
			case phiguard.P0:
				f.Class = phiguard.P1
			case phiguard.P1, phiguard.P2, phiguard.P3:
			default:
				return Definition{}, ErrInvalid
			}
			answered++
		default:
			return Definition{}, ErrInvalid
		}
		out.Fields[i] = f
	}
	if answered == 0 {
		return Definition{}, ErrInvalid
	}
	switch d.Signature {
	case SignatureNone:
		if strings.TrimSpace(d.Statement) != "" {
			return Definition{}, ErrInvalid
		}
	case SignatureOneSigner:
		out.Statement = strings.TrimSpace(d.Statement)
		if !okLongText(out.Statement, MaxStatementRunes) {
			return Definition{}, ErrInvalid
		}
	default:
		return Definition{}, ErrInvalid
	}
	return out, nil
}

func checkOptions(in []string) ([]string, error) {
	if len(in) == 0 || len(in) > MaxOptions {
		return nil, ErrInvalid
	}
	out := make([]string, len(in))
	seen := make(map[string]bool, len(in))
	for i, o := range in {
		o = strings.TrimSpace(o)
		if !okText(o, MaxOptionRunes) || seen[o] {
			return nil, ErrInvalid
		}
		seen[o] = true
		out[i] = o
	}
	return out, nil
}

// Canonical is the definition's canonical bytes: its JSON, fields in order,
// no whitespace. Encoding a checked Definition is deterministic, so the
// bytes can be rebuilt from a stored copy.
func (d Definition) Canonical() ([]byte, error) { return json.Marshal(d) }

// SHA256 is the lower-case hex SHA-256 of Canonical.
func (d Definition) SHA256() (string, error) {
	b, err := d.Canonical()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// okText reports whether s is non-empty, valid UTF-8, at most max runes and
// free of control characters.
func okText(s string, max int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !hasControl(s, false)
}

// okLongText is okText allowing line breaks and tabs.
func okLongText(s string, max int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !hasControl(s, true)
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

// Answers maps a field key to its answer.
type Answers map[string]string

// String never shows an answer.
func (a Answers) String() string { return fmt.Sprintf("Answers{%d}", len(a)) }

// GoString never shows an answer.
func (a Answers) GoString() string { return a.String() }

// LogValue never shows an answer.
func (a Answers) LogValue() slog.Value { return slog.IntValue(len(a)) }

// Canonical is the answers' canonical bytes: JSON with keys sorted.
func (a Answers) Canonical() ([]byte, error) {
	if a == nil {
		a = Answers{}
	}
	return json.Marshal(map[string]string(a))
}

// Problems an answer can have, reported by AnswerError.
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

func (e *AnswerError) Error() string { return "forms: answer to " + e.Key + ": " + e.Problem }

// Unwrap makes every AnswerError an ErrInvalid.
func (e *AnswerError) Unwrap() error { return ErrInvalid }

// Validate checks complete answers against the definition and returns them
// trimmed, with empty optional answers dropped. The first problem found is
// reported, unknown keys first, then in field order.
func (d Definition) Validate(answers Answers) (Answers, error) { return d.validate(answers, true) }

// ValidateDraft checks answers as Validate does, except that a missing
// required answer is allowed: a draft may be saved part-way.
func (d Definition) ValidateDraft(answers Answers) (Answers, error) {
	return d.validate(answers, false)
}

func (d Definition) validate(answers Answers, complete bool) (Answers, error) {
	for key := range answers {
		f, ok := d.Field(key)
		if !ok || f.Kind == KindInfo {
			return nil, &AnswerError{Key: safeKey(key), Problem: ProblemUnknownKey}
		}
	}
	out := make(Answers, len(answers))
	for _, f := range d.Fields {
		if f.Kind == KindInfo {
			continue
		}
		v := strings.TrimSpace(answers[f.Key])
		if v == "" {
			if f.Required && complete {
				return nil, &AnswerError{Key: f.Key, Problem: ProblemRequired}
			}
			continue
		}
		if !utf8.ValidString(v) {
			return nil, &AnswerError{Key: f.Key, Problem: ProblemBadText}
		}
		if p := checkAnswer(f, v); p != "" {
			return nil, &AnswerError{Key: f.Key, Problem: p}
		}
		out[f.Key] = v
	}
	return out, nil
}

func checkAnswer(f Field, v string) string {
	switch f.Kind {
	case KindText:
		if utf8.RuneCountInString(v) > MaxTextRunes {
			return ProblemTooLong
		}
		if hasControl(v, false) {
			return ProblemBadText
		}
	case KindLongText:
		if utf8.RuneCountInString(v) > MaxLongTextRunes {
			return ProblemTooLong
		}
		if hasControl(v, true) {
			return ProblemBadText
		}
	case KindDate:
		t, err := time.Parse(DateLayout, v)
		if err != nil || t.Format(DateLayout) != v {
			return ProblemBadDate
		}
	case KindChoice:
		for _, o := range f.Options {
			if o == v {
				return ""
			}
		}
		return ProblemBadChoice
	case KindYesNo:
		if v != Yes && v != No {
			return ProblemBadYesNo
		}
	default:
		return ProblemBadText
	}
	return ""
}

// safeKey returns key when it has the shape of a field key, else a marker:
// an unknown key comes from the caller and may be anything.
func safeKey(key string) string {
	if len(key) <= maxFieldKeyLength && fieldKeyRE.MatchString(key) {
		return key
	}
	return "?"
}
