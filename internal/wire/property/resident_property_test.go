package property

import "testing"

// Account pages need a customer portal to join.
func TestAccountPagesNeedPortal(t *testing.T) {
	if AccountPages(nil, nil, nil, nil, nil) == nil {
		t.Error("account pages without a customer portal")
	}
}
