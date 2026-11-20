package x12

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Envelope is what the writer needs to open and close an interchange. Every
// value is injected, never read from a clock or a counter, so the same input
// always writes the same bytes.
type Envelope struct {
	Separators Separators

	// ISA05-ISA08: interchange sender and receiver qualifier and id. The ids
	// are padded to 15 characters.
	SenderQualifier   string
	SenderID          string
	ReceiverQualifier string
	ReceiverID        string

	// GS02 and GS03: application sender and receiver codes.
	AppSenderCode   string
	AppReceiverCode string

	// FunctionalID is GS01, such as "HC" for an 837 or "FA" for a 999.
	FunctionalID string
	// Version is GS08 and ST03, such as "005010X222A1".
	Version string

	// InterchangeControl is ISA13 and IEA02, 1 to 999999999.
	InterchangeControl int
	// GroupControl is GS06 and GE02, 1 to 999999999.
	GroupControl int

	// At is the interchange and group date and time.
	At time.Time
	// Production selects ISA15 "P"; false sends "T", test.
	Production bool
	// AckRequested selects ISA14 "1".
	AckRequested bool
	// LineBreak writes a line break after each segment terminator, for
	// reading by eye. It is not part of the data.
	LineBreak bool
}

// Writer builds one interchange with one functional group of transaction
// sets. Use NewWriter, then for each set Begin, Seg..., End; then Finish.
type Writer struct {
	env      Envelope
	b        strings.Builder
	err      error
	inSet    bool
	setCount int // segments in the current set, ST and SE included
	setCtrl  string
	sets     int
	segNo    int
}

// NewWriter validates the envelope and writes ISA and GS.
func NewWriter(env Envelope) (*Writer, error) {
	w := &Writer{env: env}
	if err := env.Separators.Validate(); err != nil {
		return nil, err
	}
	if env.InterchangeControl < 1 || env.InterchangeControl > 999999999 ||
		env.GroupControl < 1 || env.GroupControl > 999999999 {
		return nil, Errf(CodeControlNumber, 0)
	}
	if len(env.SenderID) > 15 || len(env.ReceiverID) > 15 || len(env.SenderQualifier) != 2 ||
		len(env.ReceiverQualifier) != 2 || env.FunctionalID == "" || env.Version == "" ||
		env.AppSenderCode == "" || env.AppReceiverCode == "" || env.At.IsZero() {
		return nil, Errf(CodeEnvelope, 0)
	}
	at := env.At.UTC()
	usage, ack := "T", "0"
	if env.Production {
		usage = "P"
	}
	if env.AckRequested {
		ack = "1"
	}
	w.seg("ISA", "00", strings.Repeat(" ", 10), "00", strings.Repeat(" ", 10),
		env.SenderQualifier, pad(env.SenderID, 15), env.ReceiverQualifier, pad(env.ReceiverID, 15),
		at.Format("060102"), at.Format("1504"), string(env.Separators.Repetition), "00501",
		fmt.Sprintf("%09d", env.InterchangeControl), ack, usage, string(env.Separators.Component))
	w.seg("GS", env.FunctionalID, env.AppSenderCode, env.AppReceiverCode,
		at.Format("20060102"), at.Format("1504"), strconv.Itoa(env.GroupControl), "X", env.Version)
	if w.err != nil {
		return nil, w.err
	}
	return w, nil
}

func pad(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(s))
}

// Comp joins components with the component separator. Use it for composite
// elements; Seg checks each component.
func (w *Writer) Comp(parts ...string) string {
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	for _, p := range parts {
		if w.err == nil && !w.clean(p) {
			w.err = Errf(CodeContent, w.segNo+1)
		}
	}
	return strings.Join(parts, string(w.env.Separators.Component))
}

// clean reports whether s holds only printable ASCII and no separator.
func (w *Writer) clean(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e || w.env.Separators.has(c) {
			return false
		}
	}
	return true
}

// seg writes one segment, dropping trailing empty elements. ISA keeps all.
func (w *Writer) seg(id string, elems ...string) {
	if w.err != nil {
		return
	}
	w.segNo++
	if id != "ISA" {
		for len(elems) > 0 && elems[len(elems)-1] == "" {
			elems = elems[:len(elems)-1]
		}
	}
	sep := w.env.Separators
	w.b.WriteString(id)
	for i, e := range elems {
		w.b.WriteByte(sep.Element)
		ok := true
		if id == "ISA" && (i == 10 || i == 15) {
			ok = len(e) == 1 // the separator characters themselves
		} else {
			// A composite was built by Comp and may hold the component
			// separator; it may hold no other separator.
			for j := 0; j < len(e); j++ {
				c := e[j]
				if c < 0x20 || c > 0x7e || c == sep.Element || c == sep.Segment || c == sep.Repetition {
					ok = false
				}
			}
		}
		if !ok {
			w.err = Errf(CodeContent, w.segNo)
			return
		}
		w.b.WriteString(e)
	}
	w.b.WriteByte(sep.Segment)
	if w.env.LineBreak {
		w.b.WriteByte('\n')
	}
	if w.inSet {
		w.setCount++
	}
}

// Begin opens a transaction set: ST*id*control*version.
func (w *Writer) Begin(setID string, control int) {
	if w.err != nil {
		return
	}
	if w.inSet || control < 1 || control > 999999999 {
		w.err = Errf(CodeEnvelope, w.segNo+1)
		return
	}
	w.inSet = true
	w.setCount = 0
	w.setCtrl = fmt.Sprintf("%04d", control)
	w.seg("ST", setID, w.setCtrl, w.env.Version)
}

// Seg writes one segment inside the open set.
func (w *Writer) Seg(id string, elems ...string) {
	if w.err == nil && !w.inSet {
		w.err = Errf(CodeEnvelope, w.segNo+1)
		return
	}
	w.seg(id, elems...)
}

// SetControl returns the control number of the open set as written in ST02.
func (w *Writer) SetControl() string { return w.setCtrl }

// End closes the open set with SE carrying its segment count, ST and SE
// included, and its control number.
func (w *Writer) End() {
	if w.err != nil {
		return
	}
	if !w.inSet {
		w.err = Errf(CodeEnvelope, w.segNo+1)
		return
	}
	w.seg("SE", strconv.Itoa(w.setCount+1), w.setCtrl)
	w.inSet = false
	w.sets++
}

// Finish writes GE and IEA and returns the interchange.
func (w *Writer) Finish() ([]byte, error) {
	if w.err == nil && (w.inSet || w.sets == 0) {
		w.err = Errf(CodeEnvelope, w.segNo+1)
	}
	w.seg("GE", strconv.Itoa(w.sets), strconv.Itoa(w.env.GroupControl))
	w.seg("IEA", "1", fmt.Sprintf("%09d", w.env.InterchangeControl))
	if w.err != nil {
		return nil, w.err
	}
	return []byte(w.b.String()), nil
}

// Err returns the first error the writer met.
func (w *Writer) Err() error { return w.err }
