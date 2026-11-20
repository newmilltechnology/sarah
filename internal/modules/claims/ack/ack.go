// Package ack reads the acknowledgements a clearinghouse sends back for an
// 837: the 999 implementation acknowledgement (005010X231A1), which accepts
// or rejects each transaction set, and the 277CA claim acknowledgement
// (005010X214), which accepts or rejects each claim. It reads them at a basic
// level, with the Go standard library only, and skips segments it does not
// need. Errors are x12 *Error values: a code and a position, never content.
//
// Conformance to the full implementation guides is unverified.
package ack

import (
	"newmill-platform/internal/modules/claims/x12"
)

// The versions this package reads.
const (
	Version999   = "005010X231A1"
	Version277CA = "005010X214"
)

// SetAck is a 999's answer for one transaction set of the original file.
type SetAck struct {
	SetID    string // AK201, such as "837"
	Control  string // AK202, the original ST02
	Code     string // IK501
	Accepted bool   // IK501 "A" accepted or "E" accepted with errors
}

// Ack999 is one 999 transaction set: its answer for one functional group of
// the original file.
type Ack999 struct {
	GroupControl string // AK102, the original GS06
	GroupCode    string // AK901
	Accepted     bool   // AK901 "A" or "E"; "P" partial counts as not accepted
	Sets         []SetAck
}

func accepted(code string) bool { return code == "A" || code == "E" }

// Parse999 reads every 999 transaction set of an interchange.
func Parse999(data []byte) ([]Ack999, error) {
	ic, err := x12.Parse(data)
	if err != nil {
		return nil, err
	}
	var out []Ack999
	for _, g := range ic.Groups {
		if g.FunctionalID() != "FA" || g.Version() != Version999 {
			return nil, x12.Errf(x12.CodeUnsupported, 0)
		}
		for _, s := range g.Sets {
			if s.ID() != "999" {
				return nil, x12.Errf(x12.CodeUnsupported, s.Start)
			}
			a := Ack999{}
			var cur *SetAck
			sawAK9 := false
			for i, seg := range s.Body {
				switch seg.ID() {
				case "AK1":
					a.GroupControl = seg.El(2)
				case "AK2":
					a.Sets = append(a.Sets, SetAck{SetID: seg.El(1), Control: seg.El(2)})
					cur = &a.Sets[len(a.Sets)-1]
				case "IK5":
					if cur == nil || seg.El(1) == "" {
						return nil, x12.Errf(x12.CodeSyntax, s.Pos(i))
					}
					cur.Code, cur.Accepted = seg.El(1), accepted(seg.El(1))
				case "AK9":
					if seg.El(1) == "" {
						return nil, x12.Errf(x12.CodeSyntax, s.Pos(i))
					}
					a.GroupCode, a.Accepted, sawAK9 = seg.El(1), accepted(seg.El(1)), true
				}
			}
			if a.GroupControl == "" || !sawAK9 {
				return nil, x12.Errf(x12.CodeSyntax, s.Start)
			}
			out = append(out, a)
		}
	}
	return out, nil
}

// Outcome is a 277CA claim-level outcome.
type Outcome string

// The outcomes.
const (
	OutcomeAccepted Outcome = "accepted"
	OutcomeRejected Outcome = "rejected"
	OutcomeOther    Outcome = "other"
)

// ClaimStatus is a 277CA's first status for one claim.
type ClaimStatus struct {
	PatientControlNumber string // TRN02 at the claim level
	PayerClaimNumber     string // REF*1K, when sent
	Category             string // STC01-1, such as "A1"
	Status               string // STC01-2
	Outcome              Outcome
}

// outcomeOf maps a claim status category code: A1 and A2 (received,
// accepted into adjudication) are accepted; A3, A4, A6, A7 and A8 are
// rejections; anything else is other.
func outcomeOf(category string) Outcome {
	switch category {
	case "A1", "A2":
		return OutcomeAccepted
	case "A3", "A4", "A6", "A7", "A8":
		return OutcomeRejected
	default:
		return OutcomeOther
	}
}

// Parse277CA reads the claim-level statuses of every 277 transaction set of
// an interchange. A claim level is an HL whose level code is "PT".
func Parse277CA(data []byte) ([]ClaimStatus, error) {
	ic, err := x12.Parse(data)
	if err != nil {
		return nil, err
	}
	var out []ClaimStatus
	for _, g := range ic.Groups {
		if g.FunctionalID() != "HN" || g.Version() != Version277CA {
			return nil, x12.Errf(x12.CodeUnsupported, 0)
		}
		for _, s := range g.Sets {
			if s.ID() != "277" {
				return nil, x12.Errf(x12.CodeUnsupported, s.Start)
			}
			var cur *ClaimStatus
			for i, seg := range s.Body {
				switch seg.ID() {
				case "HL":
					cur = nil
					if seg.El(3) == "PT" {
						out = append(out, ClaimStatus{Outcome: OutcomeOther})
						cur = &out[len(out)-1]
					}
				case "TRN":
					if cur != nil && seg.El(1) == "2" {
						cur.PatientControlNumber = seg.El(2)
					}
				case "REF":
					if cur != nil && seg.El(1) == "1K" {
						cur.PayerClaimNumber = seg.El(2)
					}
				case "STC":
					if cur == nil || cur.Category != "" {
						continue
					}
					comp := ic.Components(seg.El(1))
					if len(comp) < 2 || comp[0] == "" {
						return nil, x12.Errf(x12.CodeSyntax, s.Pos(i))
					}
					cur.Category, cur.Status, cur.Outcome = comp[0], comp[1], outcomeOf(comp[0])
				}
			}
		}
	}
	for _, c := range out {
		if c.PatientControlNumber == "" {
			return nil, x12.Errf(x12.CodeSyntax, 0)
		}
	}
	return out, nil
}
