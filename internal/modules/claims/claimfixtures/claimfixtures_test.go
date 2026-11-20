package claimfixtures

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/claims"
)

func TestFixturesAreSyntheticAndValid(t *testing.T) {
	c := Claim()
	if !c.Synthetic || c.Validate() != nil {
		t.Fatalf("claim: synthetic %v, validate %v", c.Synthetic, c.Validate())
	}
	p := Payer()
	if !strings.HasPrefix(p.Name, "SYNTH") || p.Validate() != nil {
		t.Fatal("payer must be named SYNTH and valid")
	}
	if Coverage().Validate() != nil {
		t.Fatal("coverage invalid")
	}
	if !claims.ValidNPI(RenderingNPI) || !claims.ValidNPI(BillingNPI) {
		t.Fatal("fixture NPIs invalid")
	}
}

func TestNPIPanicsOnBadStem(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	NPI("12")
}
