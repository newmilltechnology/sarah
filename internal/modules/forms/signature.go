package forms

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"
)

// Signature kinds.
const (
	MarkTyped = "typed"
	MarkDrawn = "drawn"
)

// Signer kinds in v1. A staff signer signs on their own session; an
// in-person signer is someone a signed-in staff member hands the screen to.
// Portal signers come later, with the portal's link purpose.
const (
	SignerStaff    = "staff"
	SignerInPerson = "in_person"
)

// Identity checks: how the signer was known when they signed.
const (
	IdentityStaffSession = "staff_session"
)

// Limits on a mark.
const (
	MaxTypedNameRunes = 200
	MaxStrokes        = 50
	MaxStrokePoints   = 2000
	MaxTotalPoints    = 20000
	// StrokeBox is the top of each axis of a drawn point: 0..StrokeBox.
	StrokeBox = 1000
)

// Point is one drawn point, [x, y], y down. The signing pad is three wide by
// one high; each axis is scaled to 0..StrokeBox on its own.
type Point [2]int

// Mark is what the signer made: a typed name, or drawn strokes. Never shown
// in a log or an error.
type Mark struct {
	Kind      string    `json:"kind"`
	TypedName string    `json:"typed_name,omitempty"`
	Strokes   [][]Point `json:"strokes,omitempty"`
}

// String never shows the mark.
func (m Mark) String() string { return "Mark{" + m.Kind + "}" }

// GoString never shows the mark.
func (m Mark) GoString() string { return m.String() }

// LogValue never shows the mark.
func (m Mark) LogValue() slog.Value { return slog.StringValue(m.Kind) }

// CheckMark refuses a bad mark and returns it with a typed name trimmed.
// A typed mark has a name and no strokes; a drawn one has strokes, each of
// at least one point, all inside the box, and no name.
func CheckMark(m Mark) (Mark, error) {
	switch m.Kind {
	case MarkTyped:
		m.TypedName = strings.TrimSpace(m.TypedName)
		if len(m.Strokes) != 0 || m.TypedName == "" || !utf8.ValidString(m.TypedName) ||
			utf8.RuneCountInString(m.TypedName) > MaxTypedNameRunes || hasControl(m.TypedName, false) {
			return Mark{}, ErrInvalid
		}
		m.Strokes = nil
	case MarkDrawn:
		if m.TypedName != "" || len(m.Strokes) == 0 || len(m.Strokes) > MaxStrokes {
			return Mark{}, ErrInvalid
		}
		total := 0
		strokes := make([][]Point, len(m.Strokes))
		for i, s := range m.Strokes {
			if len(s) == 0 || len(s) > MaxStrokePoints {
				return Mark{}, ErrInvalid
			}
			total += len(s)
			for _, p := range s {
				if p[0] < 0 || p[0] > StrokeBox || p[1] < 0 || p[1] > StrokeBox {
					return Mark{}, ErrInvalid
				}
			}
			strokes[i] = append([]Point(nil), s...)
		}
		if total > MaxTotalPoints {
			return Mark{}, ErrInvalid
		}
		m.Strokes = strokes
	default:
		return Mark{}, ErrInvalid
	}
	return m, nil
}

// Canonical is the mark's canonical bytes: its JSON.
func (m Mark) Canonical() ([]byte, error) { return json.Marshal(m) }

// Signature is the record of one signing. The mark is held separately,
// sealed.
type Signature struct {
	ID             string
	TenantID       string
	ResponseID     string
	Kind           string
	SignerKind     string
	SignerUserID   string
	IdentityCheck  string
	DocumentSHA256 string
	PDFDocumentID  string // "" until the signed PDF is stored
	PDFSHA256      string // "" until the signed PDF is stored
	ConsentText    string // the consent wording the signer agreed to
	SignedAt       time.Time
	Synthetic      bool
}

// String shows ids only.
func (s Signature) String() string {
	return fmt.Sprintf("Signature{ID:%s, TenantID:%s}", s.ID, s.TenantID)
}

// LogValue shows ids only.
func (s Signature) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", s.ID), slog.String("tenant_id", s.TenantID))
}

// ValidSignerKind reports whether k is a v1 signer kind.
func ValidSignerKind(k string) bool { return k == SignerStaff || k == SignerInPerson }

// Signed is everything the document hash covers.
type Signed struct {
	TenantID         string
	ResponseID       string
	VersionID        string
	DefinitionSHA256 string
	Answers          Answers
	Statement        string
	ConsentText      string
	Mark             Mark
	SignerKind       string
	SignerUserID     string
	IdentityCheck    string
	SignedAt         time.Time
}

// hashDomain names the encoding, so a later change of fields is a new name.
const hashDomain = "newmill.forms.sign.v1"

// DocumentSHA256 is the lower-case hex SHA-256 over a length-prefixed
// encoding of every field of s, in a fixed order: each field preceded by its
// byte length as a 64-bit big-endian integer, as the audit chain encodes an
// event. SignedAt is UTC RFC 3339 with nanoseconds.
func DocumentSHA256(s Signed) (string, error) {
	answers, err := s.Answers.Canonical()
	if err != nil {
		return "", err
	}
	mark, err := s.Mark.Canonical()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, f := range [][]byte{
		[]byte(hashDomain), []byte(s.TenantID), []byte(s.ResponseID), []byte(s.VersionID), []byte(s.DefinitionSHA256),
		answers, []byte(s.Statement), []byte(s.ConsentText), mark, []byte(s.SignerKind), []byte(s.SignerUserID),
		[]byte(s.IdentityCheck), []byte(s.SignedAt.UTC().Format(time.RFC3339Nano)),
	} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		h.Write(n[:])
		h.Write(f)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// AnswersAAD binds sealed answers to their tenant and response.
func AnswersAAD(tenantID, responseID string) []byte {
	return []byte("forms.answers:" + tenantID + ":" + responseID)
}

// MarkAAD binds a sealed mark to its tenant and signature.
func MarkAAD(tenantID, signatureID string) []byte {
	return []byte("forms.mark:" + tenantID + ":" + signatureID)
}
