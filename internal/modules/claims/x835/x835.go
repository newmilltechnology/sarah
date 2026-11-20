// Package x835 reads ASC X12 835 health care claim payment/advice files,
// version 005010X221A1, into the Claims module's Remittance values, with the
// Go standard library only.
//
// It reads BPR, TRN, N1 (payer), CLP, CAS, SVC, REF*6R, and PLB, and skips
// every other segment, so a payer's extra segments do not stop a file. A
// malformed envelope, a transaction that is not an 835 of this version, or a
// malformed segment it does read is refused with an x12 *Error carrying a
// code and a segment position, never content.
//
// Conformance to the full implementation guide is unverified; this reader
// covers the segments the module needs.
package x835

import (
	"strconv"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/x12"
)

// Version is GS08 and ST03 of an 835.
const Version = "005010X221A1"

// ClaimPayment is one CLP loop: the patient control number the payer echoed
// (CLP01; see claims.PatientControlNumber) and the remittance read from it.
// Remit.ID, TenantID, ClaimRef, ReceivedAt and Synthetic are left for the
// caller, who finds the claim by the control number.
type ClaimPayment struct {
	PatientControlNumber string
	Remit                claims.Remittance
}

// ProviderAdjustment is one PLB adjustment: a reason code, its reference and
// an amount in cents (positive reduces the payment).
type ProviderAdjustment struct {
	ProviderID  string
	Reason      string
	Reference   string
	AmountCents int64
}

// Payment is one 835 transaction set.
type Payment struct {
	SetControl          string
	PaymentCents        int64  // BPR02
	Method              string // BPR04, such as "ACH", "CHK" or "NON"
	TraceNumber         string // TRN02
	PayerName           string // N1*PR N102
	PayerID             string // N1*PR N104
	Claims              []ClaimPayment
	ProviderAdjustments []ProviderAdjustment
}

// Parse reads every 835 transaction set of an interchange.
func Parse(data []byte) ([]Payment, error) {
	ic, err := x12.Parse(data)
	if err != nil {
		return nil, err
	}
	var out []Payment
	for _, g := range ic.Groups {
		if g.FunctionalID() != "HP" || g.Version() != Version {
			return nil, x12.Errf(x12.CodeUnsupported, 0)
		}
		for _, s := range g.Sets {
			if s.ID() != "835" || s.ST.El(3) != Version {
				return nil, x12.Errf(x12.CodeUnsupported, s.Start)
			}
			p, err := readSet(ic, s)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
	}
	return out, nil
}

func cents(s x12.Segment, n int, pos int, required bool) (int64, error) {
	v := s.El(n)
	if v == "" && !required {
		return 0, nil
	}
	c, ok := x12.ParseCents(v)
	if !ok {
		return 0, x12.Errf(x12.CodeSyntax, pos)
	}
	return c, nil
}

func number(s string, def int, pos int) (int, error) {
	if s == "" {
		return def, nil
	}
	// Units may be sent as a decimal such as "1" or "1.0"; whole units only.
	c, ok := x12.ParseCents(s)
	if !ok || c%100 != 0 || c < 0 {
		return 0, x12.Errf(x12.CodeSyntax, pos)
	}
	return int(c / 100), nil
}

func readSet(ic *x12.Interchange, s x12.Set) (Payment, error) {
	p := Payment{SetControl: s.Control()}
	var claim *ClaimPayment
	var line *claims.LinePayment
	for i, seg := range s.Body {
		pos := s.Pos(i)
		switch seg.ID() {
		case "BPR":
			v, err := cents(seg, 2, pos, true)
			if err != nil {
				return p, err
			}
			p.PaymentCents, p.Method = v, seg.El(4)
		case "TRN":
			p.TraceNumber = seg.El(2)
		case "N1":
			if seg.El(1) == "PR" {
				p.PayerName, p.PayerID = seg.El(2), seg.El(4)
			}
		case "CLP":
			if seg.El(1) == "" || seg.El(2) == "" {
				return p, x12.Errf(x12.CodeSyntax, pos)
			}
			p.Claims = append(p.Claims, ClaimPayment{PatientControlNumber: seg.El(1)})
			claim = &p.Claims[len(p.Claims)-1]
			line = nil
			r := &claim.Remit
			r.StatusCode = seg.El(2)
			r.PayerClaimControlNumber = seg.El(7)
			var err error
			if r.ChargeCents, err = cents(seg, 3, pos, true); err != nil {
				return p, err
			}
			if r.PaidCents, err = cents(seg, 4, pos, true); err != nil {
				return p, err
			}
			if r.PatientRespCents, err = cents(seg, 5, pos, false); err != nil {
				return p, err
			}
		case "CAS":
			if claim == nil {
				return p, x12.Errf(x12.CodeSyntax, pos)
			}
			adj, err := readCAS(seg, pos)
			if err != nil {
				return p, err
			}
			if line != nil {
				line.Adjustments = append(line.Adjustments, adj...)
			} else {
				claim.Remit.Adjustments = append(claim.Remit.Adjustments, adj...)
			}
		case "SVC":
			if claim == nil {
				return p, x12.Errf(x12.CodeSyntax, pos)
			}
			comp := ic.Components(seg.El(1))
			if len(comp) < 2 || comp[1] == "" {
				return p, x12.Errf(x12.CodeSyntax, pos)
			}
			l := claims.LinePayment{Code: comp[1], LineNumber: len(claim.Remit.Lines) + 1}
			for _, m := range comp[2:] {
				if m != "" {
					l.Modifiers = append(l.Modifiers, m)
				}
			}
			var err error
			if l.ChargeCents, err = cents(seg, 2, pos, true); err != nil {
				return p, err
			}
			if l.PaidCents, err = cents(seg, 3, pos, true); err != nil {
				return p, err
			}
			if l.Units, err = number(seg.El(5), 1, pos); err != nil {
				return p, err
			}
			claim.Remit.Lines = append(claim.Remit.Lines, l)
			line = &claim.Remit.Lines[len(claim.Remit.Lines)-1]
		case "REF":
			if seg.El(1) == "6R" && line != nil {
				if n, err := strconv.Atoi(seg.El(2)); err == nil && n > 0 {
					line.LineNumber = n
				}
			}
		case "PLB":
			adj, err := readPLB(ic, seg, pos)
			if err != nil {
				return p, err
			}
			p.ProviderAdjustments = append(p.ProviderAdjustments, adj...)
			claim, line = nil, nil
		}
	}
	return p, nil
}

// readCAS reads up to six reason/amount/quantity triples after the group.
func readCAS(seg x12.Segment, pos int) ([]claims.Adjustment, error) {
	g := claims.GroupCode(seg.El(1))
	if !g.Valid() {
		return nil, x12.Errf(x12.CodeSyntax, pos)
	}
	var out []claims.Adjustment
	for n := 2; n <= 17; n += 3 {
		reason := seg.El(n)
		if reason == "" {
			if seg.El(n+1) != "" {
				return nil, x12.Errf(x12.CodeSyntax, pos)
			}
			continue
		}
		if !claims.ValidCARC(reason) {
			return nil, x12.Errf(x12.CodeSyntax, pos)
		}
		amt, err := cents(seg, n+1, pos, true)
		if err != nil {
			return nil, err
		}
		qty, err := number(seg.El(n+2), 0, pos)
		if err != nil {
			return nil, err
		}
		out = append(out, claims.Adjustment{Group: g, Reason: reason, AmountCents: amt, Quantity: qty})
	}
	if len(out) == 0 {
		return nil, x12.Errf(x12.CodeSyntax, pos)
	}
	return out, nil
}

// readPLB reads up to six reason/amount pairs after the provider and date.
func readPLB(ic *x12.Interchange, seg x12.Segment, pos int) ([]ProviderAdjustment, error) {
	var out []ProviderAdjustment
	for n := 3; n <= 13; n += 2 {
		if seg.El(n) == "" {
			continue
		}
		comp := ic.Components(seg.El(n))
		amt, err := cents(seg, n+1, pos, true)
		if err != nil {
			return nil, err
		}
		a := ProviderAdjustment{ProviderID: seg.El(1), Reason: comp[0], AmountCents: amt}
		if len(comp) > 1 {
			a.Reference = comp[1]
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, x12.Errf(x12.CodeSyntax, pos)
	}
	return out, nil
}
