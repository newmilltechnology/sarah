package claimstore

import (
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
)

func TestValidateRemittance(t *testing.T) {
	ok := claims.Remittance{ID: claimfixtures.CoverageID, TenantID: claimfixtures.TenantID, ClaimRef: claimfixtures.ClaimID,
		Adjustments: []claims.Adjustment{{Group: "CO", Reason: "45"}}, ReceivedAt: time.Now(), Synthetic: true}
	if err := ValidateRemittance(ok); err != nil {
		t.Fatal(err)
	}
	for i, f := range []func(*claims.Remittance){
		func(r *claims.Remittance) { r.ID = "SYNTH" },
		func(r *claims.Remittance) { r.Synthetic = false },
		func(r *claims.Remittance) { r.ReceivedAt = time.Time{} },
		func(r *claims.Remittance) { r.Adjustments = []claims.Adjustment{{Group: "XX", Reason: "1"}} },
		func(r *claims.Remittance) {
			r.Lines = []claims.LinePayment{{Adjustments: []claims.Adjustment{{Group: "CO", Reason: "SYNTH"}}}}
		},
	} {
		r := ok
		f(&r)
		if ValidateRemittance(r) == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}
