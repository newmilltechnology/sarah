package serverwire

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/invoicing/invsvc"
)

// Invoicing is in the full build, after payments, which it needs.
func TestInvoicingInFullBuild(t *testing.T) {
	mods := All()
	if !module.Has(mods, invsvc.ServiceName) {
		t.Fatal("invoicing is not in the full build")
	}
	pay, inv := -1, -1
	for n, m := range mods {
		switch m.Name {
		case "payments":
			pay = n
		case invsvc.ServiceName:
			inv = n
		}
	}
	if pay < 0 || inv < pay {
		t.Fatalf("invoicing at %d comes before payments at %d", inv, pay)
	}
}
