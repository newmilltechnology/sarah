package fakech

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/ack"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/x12"
	"newmill-platform/internal/modules/claims/x835"
	"newmill-platform/internal/modules/claims/x837"
)

var ctx = context.Background()

func gen(t *testing.T, items ...x837.Item) []byte {
	t.Helper()
	out, err := x837.Generate(x837.Batch{
		Envelope: x12.Envelope{
			Separators: x12.DefaultSeparators, SenderQualifier: "ZZ", SenderID: "SYNTHCLINIC",
			ReceiverQualifier: "ZZ", ReceiverID: ID, AppSenderCode: "SYNTHCLINIC", AppReceiverCode: ID,
			InterchangeControl: 1, GroupControl: 77, At: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC),
		},
		Submitter:       x837.Submitter{Name: "SYNTH COUNSELING LLC", ID: "SYNTHCLINIC", ContactName: "SYNTH", Phone: "5555550100"},
		Receiver:        x837.Receiver{Name: "SYNTH FAKE", ID: ID},
		FirstSetControl: 1,
		Items:           items,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func item(c claims.Claim) x837.Item {
	return x837.Item{
		Claim:         c,
		Billing:       x837.BillingProvider{OrgName: "SYNTH COUNSELING LLC", TaxID: "000000001", Address: x837.Address{Line1: "1 SYNTH WAY", City: "SYNTHVILLE", State: "MN", Zip: "55401"}},
		RenderingName: x837.Name{Last: "SYNTHCLINICIAN", First: "ALEX"},
		Subscriber:    x837.Person{Last: "SYNTHCLIENT", First: "JORDAN", DateOfBirth: claimfixtures.Date(1990, 1, 1), Sex: "U"},
		Payer:         x837.Payer{Name: claimfixtures.PayerName},
	}
}

func fetch(t *testing.T, f *Fake, tenant string) ([]ack.Ack999, []ack.ClaimStatus, []x835.Payment) {
	t.Helper()
	files, err := f.Acknowledgements(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var a []ack.Ack999
	var s []ack.ClaimStatus
	for _, file := range files {
		switch file.Kind {
		case clearinghouse.Kind999:
			got, err := ack.Parse999(file.Data)
			if err != nil {
				t.Fatalf("999: %v", err)
			}
			a = append(a, got...)
		case clearinghouse.Kind277CA:
			got, err := ack.Parse277CA(file.Data)
			if err != nil {
				t.Fatalf("277CA: %v", err)
			}
			s = append(s, got...)
		default:
			t.Fatalf("ack kind %q", file.Kind)
		}
	}
	files, err = f.Remittances(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var p []x835.Payment
	for _, file := range files {
		got, err := x835.Parse(file.Data)
		if err != nil {
			t.Fatalf("835: %v", err)
		}
		p = append(p, got...)
	}
	return a, s, p
}

func TestAcceptedClaimIsPaidEightyTwenty(t *testing.T) {
	f := New(Options{})
	sub, err := f.Submit(ctx, claimfixtures.TenantID, gen(t, item(claimfixtures.Claim())))
	if err != nil || !strings.HasPrefix(sub, "SYNTHSUB") {
		t.Fatalf("Submit = %q, %v", sub, err)
	}
	a, s, p := fetch(t, f, claimfixtures.TenantID)
	if len(a) != 1 || !a[0].Accepted || a[0].GroupControl != "77" || !a[0].Sets[0].Accepted {
		t.Fatalf("999 = %+v", a)
	}
	pcn := claims.PatientControlNumber(claimfixtures.ClaimID)
	if len(s) != 1 || s[0].Outcome != ack.OutcomeAccepted || s[0].PatientControlNumber != pcn {
		t.Fatalf("277CA = %+v", s)
	}
	if len(p) != 1 || len(p[0].Claims) != 1 {
		t.Fatalf("835 = %+v", p)
	}
	r := p[0].Claims[0].Remit
	if p[0].Claims[0].PatientControlNumber != pcn || r.ChargeCents != 17550 || r.PaidCents != 14040 ||
		r.PatientRespCents != 3510 || p[0].PaymentCents != 14040 || r.PayerClaimControlNumber == "" {
		t.Fatalf("remit = %+v", r)
	}
	if r.Lines[0].PaidCents != 12000 || r.Lines[0].Adjustments[0] != (claims.Adjustment{Group: "PR", Reason: "1", AmountCents: 3000}) ||
		r.Lines[1].LineNumber != 2 || len(r.Lines[0].Modifiers) != 1 {
		t.Fatalf("lines = %+v", r.Lines)
	}
	if claims.ClaimStatusForRemit(r) != claims.StatusPaid {
		t.Fatal("status should be paid")
	}
	// Files are delivered once.
	if a, s, p := fetch(t, f, claimfixtures.TenantID); len(a)+len(s)+len(p) != 0 {
		t.Fatal("files delivered twice")
	}
}

func TestDenyCode(t *testing.T) {
	f := New(Options{DenyCode: "90785"})
	if _, err := f.Submit(ctx, claimfixtures.TenantID, gen(t, item(claimfixtures.Claim()))); err != nil {
		t.Fatal(err)
	}
	_, _, p := fetch(t, f, claimfixtures.TenantID)
	r := p[0].Claims[0].Remit
	if r.StatusCode != "1" || r.PaidCents != 12000 || r.Lines[1].PaidCents != 0 ||
		r.Lines[1].Adjustments[0] != (claims.Adjustment{Group: "CO", Reason: "50", AmountCents: 2550}) {
		t.Fatalf("remit = %+v", r)
	}
	if claims.ClaimStatusForRemit(r) != claims.StatusPartiallyPaid {
		t.Fatal("status should be partially_paid")
	}

	c := claimfixtures.Claim()
	c.Lines = c.Lines[1:]
	c.Lines[0].DiagPointers = []int{1}
	c.TotalCents = c.Total()
	if _, err := f.Submit(ctx, claimfixtures.TenantID, gen(t, item(c))); err != nil {
		t.Fatal(err)
	}
	_, _, p = fetch(t, f, claimfixtures.TenantID)
	if r := p[0].Claims[0].Remit; r.StatusCode != "4" || claims.ClaimStatusForRemit(r) != claims.StatusDenied {
		t.Fatalf("all-denied remit = %+v", r)
	}
}

func TestRejectedSet(t *testing.T) {
	f := New(Options{})
	good := gen(t, item(claimfixtures.Claim()))
	bad := bytes.Replace(good, []byte("CLM*5e000000000040008000*175.5"), []byte("CLM*5e000000000040008000*175.6"), 1)
	if _, err := f.Submit(ctx, claimfixtures.TenantID, bad); err != nil {
		t.Fatal(err)
	}
	a, s, p := fetch(t, f, claimfixtures.TenantID)
	if a[0].Accepted || a[0].GroupCode != "R" || a[0].Sets[0].Accepted {
		t.Fatalf("999 = %+v", a)
	}
	if s[0].Outcome != ack.OutcomeRejected || len(p) != 0 {
		t.Fatalf("277CA = %+v, 835 = %d", s, len(p))
	}
}

func TestPartialAcceptance(t *testing.T) {
	f := New(Options{})
	c2 := claimfixtures.Claim()
	c2.ID = "5e000000-0000-4000-8000-0000000000a2"
	out := gen(t, item(claimfixtures.Claim()), item(c2))
	// Break the second claim's rendering NPI check digit.
	i := bytes.LastIndex(out, []byte("XX*"+claimfixtures.RenderingNPI))
	out[i+3+9] = '0' + (out[i+3+9]-'0'+1)%10
	if _, err := f.Submit(ctx, claimfixtures.TenantID, out); err != nil {
		t.Fatal(err)
	}
	a, s, p := fetch(t, f, claimfixtures.TenantID)
	if a[0].GroupCode != "P" || !a[0].Sets[0].Accepted || a[0].Sets[1].Accepted {
		t.Fatalf("999 = %+v", a)
	}
	if s[0].Outcome != ack.OutcomeAccepted || s[1].Outcome != ack.OutcomeRejected || len(p) != 1 || len(p[0].Claims) != 1 {
		t.Fatalf("277CA = %+v, 835 = %+v", s, p)
	}
}

func TestUnreadableEnvelopeQueuesNothing(t *testing.T) {
	f := New(Options{})
	_, err := f.Submit(ctx, claimfixtures.TenantID, []byte("SYNTH not x12"))
	if x12.CodeOf(err) != x12.CodeEnvelope {
		t.Fatalf("err = %v", err)
	}
	if a, s, p := fetch(t, f, claimfixtures.TenantID); len(a)+len(s)+len(p) != 0 {
		t.Fatal("something was queued")
	}
	if _, err := f.Submit(ctx, "SYNTH", gen(t, item(claimfixtures.Claim()))); err != clearinghouse.ErrInvalidTenant {
		t.Fatalf("bad tenant: %v", err)
	}
}

func TestTenantIsolationAndDeterminism(t *testing.T) {
	f := New(Options{})
	g := New(Options{})
	in := gen(t, item(claimfixtures.Claim()))
	if _, err := f.Submit(ctx, claimfixtures.TenantID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Submit(ctx, claimfixtures.TenantID, in); err != nil {
		t.Fatal(err)
	}
	if a, s, p := fetch(t, f, claimfixtures.OtherTenant); len(a)+len(s)+len(p) != 0 {
		t.Fatal("other tenant received files")
	}
	fa, _ := f.Acknowledgements(ctx, claimfixtures.TenantID)
	ga, _ := g.Acknowledgements(ctx, claimfixtures.TenantID)
	fr, _ := f.Remittances(ctx, claimfixtures.TenantID)
	gr, _ := g.Remittances(ctx, claimfixtures.TenantID)
	if len(fa) != 2 || !bytes.Equal(fa[0].Data, ga[0].Data) || !bytes.Equal(fa[1].Data, ga[1].Data) || !bytes.Equal(fr[0].Data, gr[0].Data) {
		t.Fatal("output is not deterministic")
	}
}
