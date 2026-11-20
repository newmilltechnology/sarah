package claims

import "time"

// GroupCode is a claim adjustment group code (CAS01).
type GroupCode string

// The five claim adjustment group codes.
const (
	GroupContractual    GroupCode = "CO" // contractual obligation
	GroupPatientResp    GroupCode = "PR" // patient responsibility
	GroupOther          GroupCode = "OA" // other adjustment
	GroupPayerInitiated GroupCode = "PI" // payer initiated reduction
	GroupCorrection     GroupCode = "CR" // correction and reversal
)

// Valid reports whether g is one of the five group codes.
func (g GroupCode) Valid() bool {
	switch g {
	case GroupContractual, GroupPatientResp, GroupOther, GroupPayerInitiated, GroupCorrection:
		return true
	default:
		return false
	}
}

// Adjustment is one claim adjustment: a group code, a Claim Adjustment Reason
// Code (CARC) and an amount in cents. Quantity is the adjusted units, zero
// when the payer sends none.
type Adjustment struct {
	Group       GroupCode
	Reason      string // CARC, such as "1" or "45"
	AmountCents int64
	Quantity    int
}

// LinePayment is the payer's answer for one service line. LineNumber is the
// 1-based line of the claim it pays, zero when the payer did not echo one.
type LinePayment struct {
	LineNumber  int
	Code        string
	Modifiers   []string
	ChargeCents int64
	PaidCents   int64
	Units       int
	Adjustments []Adjustment
}

// Remittance is the payer's answer for one claim, from an 835.
//
// ClaimRef is the id of the Claim it answers (CLP01 echoes it).
// PayerClaimControlNumber is the payer's own number for the claim (CLP07);
// a replacement or void quotes it as Claim.OriginalRef. StatusCode is CLP02 as
// sent, such as "1" processed as primary or "4" denied.
type Remittance struct {
	ID                      string // uuid
	TenantID                string // uuid
	ClaimRef                string // uuid of the Claim
	PayerClaimControlNumber string
	StatusCode              string
	ChargeCents             int64
	PaidCents               int64
	PatientRespCents        int64
	Adjustments             []Adjustment
	Lines                   []LinePayment
	ReceivedAt              time.Time
	Synthetic               bool
}

// Clone returns a copy of r that shares no slice with it.
func (r Remittance) Clone() Remittance {
	r.Adjustments = cloneAdjustments(r.Adjustments)
	if r.Lines != nil {
		lines := make([]LinePayment, len(r.Lines))
		for i, l := range r.Lines {
			if l.Modifiers != nil {
				l.Modifiers = append([]string(nil), l.Modifiers...)
			}
			l.Adjustments = cloneAdjustments(l.Adjustments)
			lines[i] = l
		}
		r.Lines = lines
	}
	return r
}

func cloneAdjustments(a []Adjustment) []Adjustment {
	if a == nil {
		return nil
	}
	return append([]Adjustment(nil), a...)
}

// ClaimStatusForRemit returns the claim status a remittance moves an accepted
// claim to:
//
//   - denied when CLP02 is "4", or when nothing is paid and nothing is left
//     to the patient;
//   - paid when the payer's payment plus the patient's responsibility covers
//     the whole charge;
//   - partially_paid otherwise.
func ClaimStatusForRemit(r Remittance) Status {
	if r.StatusCode == "4" || (r.PaidCents == 0 && r.PatientRespCents == 0) {
		return StatusDenied
	}
	if r.PaidCents+r.PatientRespCents >= r.ChargeCents {
		return StatusPaid
	}
	return StatusPartiallyPaid
}
