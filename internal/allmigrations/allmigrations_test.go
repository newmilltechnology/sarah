package allmigrations

import (
	"testing"

	"newmill-platform/internal/migrate"
)

func TestMergedInOrder(t *testing.T) {
	merged, err := FS()
	if err != nil {
		t.Fatalf("FS: %v", err)
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	var sawClient, sawSched, sawPayments, sawNotify, sawClaims, sawTele, sawEst, sawProperty bool
	for i, m := range migs {
		if i > 0 && m.Version <= migs[i-1].Version {
			t.Fatalf("migration %d out of order", m.Version)
		}
		sawClient = sawClient || m.Version == 1004
		sawSched = sawSched || m.Version == 2005
		sawPayments = sawPayments || m.Version == 4002
		sawNotify = sawNotify || m.Version == 6001
		sawClaims = sawClaims || m.Version == 9005
		sawTele = sawTele || m.Version == 7002
		sawEst = sawEst || m.Version == 5005
		sawProperty = sawProperty || m.Version == 10006
	}
	if !sawClient || !sawSched || !sawPayments || !sawNotify || !sawClaims || !sawTele || !sawEst || !sawProperty {
		t.Fatal("a module's migrations are missing from the merged set")
	}
}
