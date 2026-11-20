// Package claims holds the insurance claims model of the Claims module: the
// professional claim a clinic bills a payer, the remittance the payer sends
// back, the payers a clinic bills and each client's insurance coverage, the
// sensitivity class of every field, the status lifecycle and the validation a
// claim must pass before it is written or sent.
//
// Privacy: a client is referred to only by ClientRef, the id of the client
// record, which lives in the Client Record module. Names, addresses and dates
// of birth needed on an outgoing 837 are supplied by the caller at generation
// time and are never stored here. Diagnosis and procedure codes are clinical
// PHI (P2); see FieldNames and Manifest.
//
// Money is always integer cents (int64). There is no float anywhere in this
// module's money path.
//
// Synthetic data only, per the project's Synthetic-Data Rule v1: Validate
// refuses a claim, payer or coverage that does not carry Synthetic true.
//
// There is no database and no network access in this package. It uses only
// internal/phiguard (field classes), internal/ids (uuid checks) and
// internal/settings (the module's per-clinic setting declarations).
package claims

import (
	"time"

	"newmill-platform/internal/ids"
)

// Frequency is the claim frequency: an original claim, a replacement of an
// earlier one, or a void of an earlier one.
type Frequency string

// The three claim frequencies this module sends.
const (
	FrequencyOriginal    Frequency = "original"
	FrequencyReplacement Frequency = "replacement"
	FrequencyVoid        Frequency = "void"
)

// X12Code returns the claim frequency type code of CLM05-3: "1" original, "7"
// replacement, "8" void. ok is false for any other value.
func (f Frequency) X12Code() (code string, ok bool) {
	switch f {
	case FrequencyOriginal:
		return "1", true
	case FrequencyReplacement:
		return "7", true
	case FrequencyVoid:
		return "8", true
	default:
		return "", false
	}
}

// Relationship is the patient's relationship to the insurance subscriber.
type Relationship string

// The relationships this module accepts.
const (
	RelationshipSelf   Relationship = "self"
	RelationshipSpouse Relationship = "spouse"
	RelationshipChild  Relationship = "child"
	RelationshipOther  Relationship = "other"
)

// X12Code returns the individual relationship code used in SBR02 and PAT01:
// "18" self, "01" spouse, "19" child, "G8" other. ok is false for any other
// value.
func (r Relationship) X12Code() (code string, ok bool) {
	switch r {
	case RelationshipSelf:
		return "18", true
	case RelationshipSpouse:
		return "01", true
	case RelationshipChild:
		return "19", true
	case RelationshipOther:
		return "G8", true
	default:
		return "", false
	}
}

// Provider is a provider on a claim: the rendering clinician or the billing
// clinic. NPI is the ten-digit National Provider Identifier; Taxonomy is the
// ten-character Health Care Provider Taxonomy code. UserRef is the uuid of the
// staff user for a rendering provider, empty for a billing provider.
type Provider struct {
	NPI      string
	Taxonomy string
	UserRef  string // uuid, may be empty
}

// MaxDiagnoses is the most diagnosis codes one professional claim carries.
const MaxDiagnoses = 12

// MaxLines is the most service lines one professional claim carries.
const MaxLines = 50

// Claim is one professional (837P) claim.
//
// ClientRef is the id of the client record and nothing else. PayerRef is the
// id of a Payer of this tenant; PayerID is that payer's electronic payer id as
// it goes on the 837. TotalCents must equal the sum of the lines' charges.
// OriginalRef is the payer claim control number of the claim a replacement or
// void refers to, and must be empty on an original.
type Claim struct {
	ID           string // uuid
	TenantID     string // uuid
	ClientRef    string // uuid of the client record, never client details
	Rendering    Provider
	Billing      Provider
	PayerRef     string // uuid of the Payer
	PayerID      string
	MemberID     string
	Relationship Relationship
	Diagnoses    []string // ICD-10-CM, 1 to MaxDiagnoses
	Lines        []ServiceLine
	Frequency    Frequency
	OriginalRef  string
	Status       Status
	TotalCents   int64
	Synthetic    bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Total returns the sum of the lines' charges in cents.
func (c Claim) Total() int64 {
	var sum int64
	for _, l := range c.Lines {
		sum += l.ChargeCents
	}
	return sum
}

// Clone returns a copy of c that shares no slice with it.
func (c Claim) Clone() Claim {
	if c.Diagnoses != nil {
		c.Diagnoses = append([]string(nil), c.Diagnoses...)
	}
	if c.Lines != nil {
		lines := make([]ServiceLine, len(c.Lines))
		for i, l := range c.Lines {
			lines[i] = l.Clone()
		}
		c.Lines = lines
	}
	return c
}

// PatientControlNumber returns the claim's patient control number for CLM01:
// the first 20 hexadecimal digits of the claim id without its hyphens. CLM01
// holds at most 20 characters, and the payer echoes it back in CLP01 of the
// 835 and TRN02 of the 277CA, where it finds the claim again. It returns ""
// for an id that is not a lower-case uuid.
func PatientControlNumber(claimID string) string {
	if !ids.IsUUID(claimID) {
		return ""
	}
	out := make([]byte, 0, 20)
	for i := 0; i < len(claimID) && len(out) < 20; i++ {
		if claimID[i] != '-' {
			out = append(out, claimID[i])
		}
	}
	return string(out)
}
