package ack

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/claims/x12"
)

// A synthetic 999 answering group 11 of an 837: set 0001 accepted, set 0002
// rejected, group partially accepted.
const sample999 = `ISA*00*          *00*          *ZZ*SYNTHCH        *ZZ*SYNTHCLINIC    *261120*0931*^*00501*000000900*0*T*:~
GS*FA*SYNTHCH*SYNTHCLINIC*20261120*0931*900*X*005010X231A1~
ST*999*0001*005010X231A1~
AK1*HC*11*005010X222A1~
AK2*837*0001*005010X222A1~
IK5*A~
AK2*837*0002*005010X222A1~
IK3*NM1*12**8~
IK4*3**7~
IK5*R*5~
AK9*P*2*2*1~
SE*10*0001~
GE*1*900~
IEA*1*000000900~
`

// A synthetic 277CA: one claim accepted, one rejected.
const sample277 = `ISA*00*          *00*          *ZZ*SYNTHCH        *ZZ*SYNTHCLINIC    *261121*0800*^*00501*000000901*0*T*:~
GS*HN*SYNTHCH*SYNTHCLINIC*20261121*0800*901*X*005010X214~
ST*277*0001*005010X214~
BHT*0085*08*SYNTHBHT*20261121*0800*TH~
HL*1**20*1~
NM1*PR*2*SYNTH HEALTH PLAN*****PI*SYNTH01~
HL*2*1*21*1~
NM1*41*2*SYNTH COUNSELING LLC*****46*SYNTHCLINIC~
HL*3*2*19*1~
NM1*85*2*SYNTH COUNSELING LLC*****XX*2999999909~
HL*4*3*PT~
NM1*QC*1*SYNTHCLIENT*JORDAN****MI*SYNTHM0001~
TRN*2*5e000000000040008000~
STC*A2:20:PR*20261121*WQ*175.5~
STC*A1:19*20261121*WQ*175.5~
REF*1K*SYNTHPCN0001~
HL*5*3*PT~
NM1*QC*1*SYNTHCLIENT*SAM****MI*SYNTHM0002~
TRN*2*5e000000000040008001~
STC*A7:562:85*20261121*U*150~
SE*19*0001~
GE*1*901~
IEA*1*000000901~
`

func TestParse999(t *testing.T) {
	got, err := Parse999([]byte(sample999))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%d acks", len(got))
	}
	a := got[0]
	if a.GroupControl != "11" || a.GroupCode != "P" || a.Accepted || len(a.Sets) != 2 {
		t.Fatalf("ack = %+v", a)
	}
	if !a.Sets[0].Accepted || a.Sets[0].Control != "0001" || a.Sets[1].Accepted || a.Sets[1].Code != "R" {
		t.Fatalf("sets = %+v", a.Sets)
	}
}

func TestParse277CA(t *testing.T) {
	got, err := Parse277CA([]byte(sample277))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d statuses", len(got))
	}
	if got[0] != (ClaimStatus{PatientControlNumber: "5e000000000040008000", PayerClaimNumber: "SYNTHPCN0001",
		Category: "A2", Status: "20", Outcome: OutcomeAccepted}) {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Outcome != OutcomeRejected || got[1].Category != "A7" || got[1].PatientControlNumber != "5e000000000040008001" {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestRefusals(t *testing.T) {
	cases := map[string]struct {
		f    func([]byte) error
		in   string
		code x12.Code
	}{
		"999 count":      {p999, strings.Replace(sample999, "SE*10", "SE*11", 1), x12.CodeCount},
		"999 version":    {p999, strings.Replace(sample999, "005010X231A1~\nST", "005010X999~\nST", 1), x12.CodeUnsupported},
		"999 no AK9":     {p999, strings.Replace(strings.Replace(sample999, "AK9*P*2*2*1~\n", "", 1), "SE*10", "SE*9", 1), x12.CodeSyntax},
		"999 IK5 orphan": {p999, strings.Replace(strings.Replace(sample999, "AK2*837*0001*005010X222A1~\n", "", 1), "SE*10", "SE*9", 1), x12.CodeSyntax},
		"999 as 277":     {p277, sample999, x12.CodeUnsupported},
		"277 bad stc":    {p277, strings.Replace(sample277, "STC*A7:562:85", "STC*A7", 1), x12.CodeSyntax},
		"277 no trn":     {p277, strings.Replace(strings.Replace(sample277, "TRN*2*5e000000000040008001~\n", "", 1), "SE*19", "SE*18", 1), x12.CodeSyntax},
		"277 control":    {p277, strings.Replace(sample277, "GE*1*901", "GE*1*902", 1), x12.CodeControlNumber},
	}
	for name, c := range cases {
		err := c.f([]byte(c.in))
		if x12.CodeOf(err) != c.code {
			t.Errorf("%s: err = %v, want %s", name, err, c.code)
		}
	}
}

func p999(b []byte) error { _, err := Parse999(b); return err }
func p277(b []byte) error { _, err := Parse277CA(b); return err }
