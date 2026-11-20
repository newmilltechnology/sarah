package x12

import (
	"strconv"
	"strings"
)

// Interchange is a parsed and envelope-checked interchange.
type Interchange struct {
	Separators Separators
	ISA        Segment
	Groups     []Group
}

// Group is one functional group: its GS and its sets.
type Group struct {
	GS   Segment
	Sets []Set
}

// FunctionalID returns GS01.
func (g Group) FunctionalID() string { return g.GS.El(1) }

// Version returns GS08.
func (g Group) Version() string { return g.GS.El(8) }

// Control returns GS06.
func (g Group) Control() string { return g.GS.El(6) }

// Set is one transaction set: its ST, the segments between ST and SE, and
// the 1-based interchange position of its ST, for error positions.
type Set struct {
	ST    Segment
	Body  []Segment
	Start int
}

// ID returns ST01, such as "837".
func (s Set) ID() string { return s.ST.El(1) }

// Control returns ST02.
func (s Set) Control() string { return s.ST.El(2) }

// Pos returns the 1-based interchange position of Body[i].
func (s Set) Pos(i int) int { return s.Start + 1 + i }

// Components splits a composite element by the interchange's component
// separator.
func (ic *Interchange) Components(el string) []string {
	return strings.Split(el, string(ic.Separators.Component))
}

// UsageProduction reports whether ISA15 is "P".
func (ic *Interchange) UsageProduction() bool { return ic.ISA.El(15) == "P" }

// Control returns ISA13.
func (ic *Interchange) Control() string { return ic.ISA.El(13) }

// isaLen is the fixed length of an ISA segment, terminator included.
const isaLen = 106

// Parse reads one interchange and checks its envelope: ISA, one or more GS
// groups each holding one or more ST sets, IEA; every SE count and control
// number, every GE count and control number, and the IEA count and control
// number. Line breaks between segments are ignored. It returns an *Error on
// any failure and never a piece of the content.
func Parse(data []byte) (*Interchange, error) {
	s := strings.TrimLeft(strings.TrimPrefix(string(data), "\xef\xbb\xbf"), " \t\r\n")
	if len(s) < isaLen || !strings.HasPrefix(s, "ISA") {
		return nil, Errf(CodeEnvelope, 1)
	}
	seps := Separators{Element: s[3], Component: s[104], Segment: s[105]}
	isaFields := strings.Split(s[:105], string(seps.Element))
	if len(isaFields) != 17 || len(isaFields[16]) != 1 || len(isaFields[11]) != 1 {
		return nil, Errf(CodeEnvelope, 1)
	}
	seps.Repetition = isaFields[11][0]
	if err := seps.Validate(); err != nil {
		return nil, err
	}
	ic := &Interchange{Separators: seps, ISA: Segment(isaFields[:16])}
	if !digits(ic.ISA.El(13), 9) || ic.ISA.El(12) != "00501" {
		return nil, Errf(CodeEnvelope, 1)
	}

	raw := strings.Split(s[isaLen:], string(seps.Segment))
	var segs []Segment
	for _, r := range raw {
		r = strings.Trim(r, " \t\r\n")
		if r == "" {
			continue
		}
		seg := Segment(strings.Split(r, string(seps.Element)))
		if !validID(seg.ID()) {
			return nil, Errf(CodeSyntax, len(segs)+2)
		}
		segs = append(segs, seg)
	}

	pos := 1 // ISA
	i := 0
	next := func() (Segment, int, bool) {
		if i >= len(segs) {
			return nil, pos + 1, false
		}
		seg := segs[i]
		i++
		pos++
		return seg, pos, true
	}
	for {
		seg, at, ok := next()
		if !ok {
			return nil, Errf(CodeEnvelope, at)
		}
		switch seg.ID() {
		case "GS":
			g, err := readGroup(seg, next)
			if err != nil {
				return nil, err
			}
			ic.Groups = append(ic.Groups, g)
		case "IEA":
			if len(ic.Groups) == 0 {
				return nil, Errf(CodeEnvelope, at)
			}
			if seg.El(1) != strconv.Itoa(len(ic.Groups)) {
				return nil, Errf(CodeCount, at)
			}
			if seg.El(2) != ic.ISA.El(13) {
				return nil, Errf(CodeControlNumber, at)
			}
			if i != len(segs) {
				return nil, Errf(CodeEnvelope, at+1)
			}
			return ic, nil
		default:
			return nil, Errf(CodeEnvelope, at)
		}
	}
}

func readGroup(gs Segment, next func() (Segment, int, bool)) (Group, error) {
	g := Group{GS: gs}
	for {
		seg, at, ok := next()
		if !ok {
			return g, Errf(CodeEnvelope, at)
		}
		switch seg.ID() {
		case "ST":
			set := Set{ST: seg, Start: at}
			if seg.El(2) == "" {
				return g, Errf(CodeEnvelope, at)
			}
			for {
				body, bat, ok := next()
				if !ok {
					return g, Errf(CodeEnvelope, bat)
				}
				switch body.ID() {
				case "SE":
					if body.El(1) != strconv.Itoa(len(set.Body)+2) {
						return g, Errf(CodeCount, bat)
					}
					if body.El(2) != seg.El(2) {
						return g, Errf(CodeControlNumber, bat)
					}
					g.Sets = append(g.Sets, set)
				case "ST", "GS", "GE", "IEA", "ISA":
					return g, Errf(CodeEnvelope, bat)
				default:
					set.Body = append(set.Body, body)
					continue
				}
				break
			}
		case "GE":
			if len(g.Sets) == 0 {
				return g, Errf(CodeEnvelope, at)
			}
			if seg.El(1) != strconv.Itoa(len(g.Sets)) {
				return g, Errf(CodeCount, at)
			}
			if seg.El(2) != gs.El(6) {
				return g, Errf(CodeControlNumber, at)
			}
			return g, nil
		default:
			return g, Errf(CodeEnvelope, at)
		}
	}
}

func digits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// validID reports whether id is two or three upper-case letters or digits,
// starting with a letter.
func validID(id string) bool {
	if len(id) < 2 || len(id) > 3 || id[0] < 'A' || id[0] > 'Z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
