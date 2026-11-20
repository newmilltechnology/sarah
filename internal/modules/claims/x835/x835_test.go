package x835

import (
	"reflect"
	"strings"
	"testing"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/x12"
)

// sample is a synthetic 835 written by hand: one payment, two claims (one
// paid with a contractual adjustment and patient responsibility, one denied),
// an unknown segment the reader must skip, and a provider-level adjustment.
// Every party is SYNTH.
const sample = `ISA*00*          *00*          *ZZ*SYNTHPAYER     *ZZ*SYNTHCLINIC    *261125*1200*^*00501*000000501*0*T*:~
GS*HP*SYNTHPAYER*SYNTHCLINIC*20261125*1200*501*X*005010X221A1~
ST*835*0001*005010X221A1~
BPR*I*144*C*ACH*CCP*01*999999999*DA*000000001*1999999999**01*999999998*DA*000000002*20261125~
TRN*1*SYNTHTRACE01*1999999999~
DTM*405*20261125~
N1*PR*SYNTH HEALTH PLAN*XV*SYNTH01~
N1*PE*SYNTH COUNSELING LLC*XX*2999999909~
LX*1~
CLP*5e000000000040008000*1*175.5*120*30*12*SYNTHPCN0001~
CAS*CO*45*25.5~
NM1*QC*1*SYNTHCLIENT*JORDAN****MI*SYNTHM0001~
ZZZ*SYNTH-UNKNOWN-SEGMENT~
SVC*HC:90837:95*150*120**1~
DTM*472*20261102~
CAS*PR*1*30~
REF*6R*1~
SVC*HC:90785*25.5*0**1~
DTM*472*20261102~
CAS*CO*45*25.5~
REF*6R*2~
CLP*5e000000000040008001*4*150*0*0*12*SYNTHPCN0002~
CAS*CO*50*150*1~
SVC*HC:90837*150*0~
PLB*2999999909*20261231*WO:SYNTHREF*-24~
SE*24*0001~
GE*1*501~
IEA*1*000000501~
`

func TestParseSample(t *testing.T) {
	got, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%d payments", len(got))
	}
	p := got[0]
	if p.PaymentCents != 14400 || p.Method != "ACH" || p.TraceNumber != "SYNTHTRACE01" ||
		p.PayerName != "SYNTH HEALTH PLAN" || p.PayerID != "SYNTH01" || p.SetControl != "0001" {
		t.Fatalf("payment header = %+v", p)
	}
	if len(p.Claims) != 2 {
		t.Fatalf("%d claims", len(p.Claims))
	}
	c := p.Claims[0]
	want := claims.Remittance{
		PayerClaimControlNumber: "SYNTHPCN0001", StatusCode: "1",
		ChargeCents: 17550, PaidCents: 12000, PatientRespCents: 3000,
		Adjustments: []claims.Adjustment{{Group: "CO", Reason: "45", AmountCents: 2550}},
		Lines: []claims.LinePayment{
			{LineNumber: 1, Code: "90837", Modifiers: []string{"95"}, ChargeCents: 15000, PaidCents: 12000, Units: 1,
				Adjustments: []claims.Adjustment{{Group: "PR", Reason: "1", AmountCents: 3000}}},
			{LineNumber: 2, Code: "90785", ChargeCents: 2550, PaidCents: 0, Units: 1,
				Adjustments: []claims.Adjustment{{Group: "CO", Reason: "45", AmountCents: 2550}}},
		},
	}
	if c.PatientControlNumber != "5e000000000040008000" || !reflect.DeepEqual(c.Remit, want) {
		t.Fatalf("claim 1 =\n%+v\nwant\n%+v", c.Remit, want)
	}
	d := p.Claims[1].Remit
	if d.StatusCode != "4" || claims.ClaimStatusForRemit(d) != claims.StatusDenied ||
		len(d.Adjustments) != 1 || d.Adjustments[0].Quantity != 1 || len(d.Lines) != 1 || d.Lines[0].Units != 1 {
		t.Fatalf("claim 2 = %+v", d)
	}
	if claims.ClaimStatusForRemit(c.Remit) != claims.StatusPartiallyPaid {
		t.Fatal("claim 1 status")
	}
	if len(p.ProviderAdjustments) != 1 || p.ProviderAdjustments[0] != (ProviderAdjustment{
		ProviderID: "2999999909", Reason: "WO", Reference: "SYNTHREF", AmountCents: -2400}) {
		t.Fatalf("PLB = %+v", p.ProviderAdjustments)
	}
}

func TestParseRefusals(t *testing.T) {
	cases := map[string]struct {
		in   string
		code x12.Code
	}{
		"envelope count": {strings.Replace(sample, "SE*24*0001", "SE*23*0001", 1), x12.CodeCount},
		"wrong version":  {strings.ReplaceAll(sample, "005010X221A1", "004010X091A1"), x12.CodeUnsupported},
		"wrong function": {strings.Replace(sample, "GS*HP*", "GS*HC*", 1), x12.CodeUnsupported},
		"bad money":      {strings.Replace(sample, "CLP*5e000000000040008000*1*175.5", "CLP*5e000000000040008000*1*175.555", 1), x12.CodeSyntax},
		"bad group":      {strings.Replace(sample, "CAS*CO*50", "CAS*XX*50", 1), x12.CodeSyntax},
		"bad carc":       {strings.Replace(sample, "CAS*CO*50", "CAS*CO*SYNTH", 1), x12.CodeSyntax},
		"cas before clp": {strings.Replace(sample, "LX*1~", "CAS*CO*45*1~", 1), x12.CodeSyntax},
		"svc no code":    {strings.Replace(sample, "SVC*HC:90837*150*0", "SVC*HC*150*0", 1), x12.CodeSyntax},
		"half units":     {strings.Replace(sample, "SVC*HC:90837:95*150*120**1", "SVC*HC:90837:95*150*120**1.5", 1), x12.CodeSyntax},
		"plb bad amount": {strings.Replace(sample, "*-24~", "*SYNTH~", 1), x12.CodeSyntax},
		"clp no status":  {strings.Replace(sample, "CLP*5e000000000040008001*4", "CLP*5e000000000040008001*", 1), x12.CodeSyntax},
		"not x12 at all": {"SYNTH not an interchange", x12.CodeEnvelope},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.in))
		if x12.CodeOf(err) != c.code {
			t.Errorf("%s: err = %v, want %s", name, err, c.code)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTH") {
			t.Errorf("%s: error carries content", name)
		}
	}
}

func TestUnknownSegmentsAndCRLF(t *testing.T) {
	in := strings.ReplaceAll(sample, "\n", "\r\n")
	if _, err := Parse([]byte(in)); err != nil {
		t.Fatal(err)
	}
}
