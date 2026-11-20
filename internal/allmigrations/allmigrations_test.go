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
	var sawClient, sawSched, sawPayments, sawNotify, sawClaims, sawEstimates bool
	for i, m := range migs {
		if i > 0 && m.Version <= migs[i-1].Version {
			t.Fatalf("migration %d out of order", m.Version)
		}
		sawClient = sawClient || m.Version == 1004
		sawSched = sawSched || m.Version == 2005
		sawPayments = sawPayments || m.Version == 4002
		sawNotify = sawNotify || m.Version == 6001
		sawClaims = sawClaims || m.Version == 9005
		sawEstimates = sawEstimates || m.Version == 5005
	}
	if !sawClient || !sawSched || !sawPayments || !sawNotify || !sawClaims || !sawEstimates {
		t.Fatal("a module's migrations are missing from the merged set")
	}
}
