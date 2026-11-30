package claims

import (
	"context"
	"testing"

	"newmill-platform/internal/module"
	claimsMod "newmill-platform/internal/modules/claims"
	"newmill-platform/internal/server"
)

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "claims" || len(m.Requires) != 2 || m.Requires[0] != "customers" || m.Requires[1] != "scheduling" ||
		m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("claims module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without a database")
	}
}

// Nothing supplies the 837 parties: every call is refused, so a
// submission sends nothing (claims_not_configured).
func TestNoClaimPartiesRefuse(t *testing.T) {
	ctx := context.Background()
	var p noClaimParties
	if _, err := p.Batch(ctx, "SYNTH-batch"); err == nil {
		t.Error("batch accepted")
	}
	if _, err := p.Item(ctx, "SYNTH-item", claimsMod.Claim{}); err == nil {
		t.Error("item accepted")
	}
}
