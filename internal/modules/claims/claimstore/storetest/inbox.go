package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimstore"
)

// runInbox is the durable inbox part of the contract: files are recorded once
// per external id, taken once, scoped to tenant and provider, and the cursor
// only moves forward.
func runInbox(t *testing.T, s claimstore.Store, tenantA, tenantB string) {
	t.Helper()
	ctx := context.Background()
	const prov = "synthch"
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	file := func(id, kind string, at time.Time) claimstore.InboxFile {
		return claimstore.InboxFile{ExternalID: id, Kind: kind, Data: []byte("SYNTH-" + id), ReceivedAt: at, Synthetic: true}
	}
	if _, ok, err := s.InboxCursor(ctx, tenantA, prov); err != nil || ok {
		t.Fatalf("InboxCursor before any poll = %v, %v", ok, err)
	}
	f1, f2, f3 := file("SYNTHF-2", "835", t0.Add(2*time.Minute)), file("SYNTHF-1", "277CA", t0.Add(time.Minute)), file("SYNTHF-3", "835", t0.Add(3*time.Minute))
	n, err := s.InboxAdd(ctx, tenantA, prov, []claimstore.InboxFile{f1, f2}, t0.Add(5*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("InboxAdd = %d, %v", n, err)
	}
	// The same files again, plus one new, with an older cursor.
	n, err = s.InboxAdd(ctx, tenantA, prov, []claimstore.InboxFile{f1, f2, f3}, t0)
	if err != nil || n != 1 {
		t.Fatalf("InboxAdd again = %d, %v", n, err)
	}
	if at, ok, err := s.InboxCursor(ctx, tenantA, prov); err != nil || !ok || !at.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("cursor moved back or lost: %v %v %v", at, ok, err)
	}
	if _, ok, _ := s.InboxCursor(ctx, tenantB, prov); ok {
		t.Fatal("cursor visible to another tenant")
	}
	if got, _ := s.InboxTake(ctx, tenantB, prov, []string{"277CA", "835"}, t0); len(got) != 0 {
		t.Fatal("inbox visible to another tenant")
	}
	if got, _ := s.InboxTake(ctx, tenantA, "otherch", []string{"277CA", "835"}, t0); len(got) != 0 {
		t.Fatal("inbox visible to another provider")
	}
	got, err := s.InboxTake(ctx, tenantA, prov, []string{"835"}, t0)
	if err != nil || len(got) != 2 || got[0].ExternalID != "SYNTHF-2" || got[1].ExternalID != "SYNTHF-3" ||
		string(got[0].Data) != "SYNTH-SYNTHF-2" || !got[0].ReceivedAt.Equal(f1.ReceivedAt) {
		t.Fatalf("InboxTake 835 = %+v, %v", got, err)
	}
	if got, _ := s.InboxTake(ctx, tenantA, prov, []string{"835"}, t0); len(got) != 0 {
		t.Fatal("a file was taken twice")
	}
	if got, _ := s.InboxTake(ctx, tenantA, prov, []string{"277CA"}, t0); len(got) != 1 || got[0].ExternalID != "SYNTHF-1" {
		t.Fatalf("InboxTake 277CA = %+v", got)
	}
	// A delivered file is still known: adding it again adds nothing.
	if n, err := s.InboxAdd(ctx, tenantA, prov, []claimstore.InboxFile{f1}, t0); err != nil || n != 0 {
		t.Fatalf("re-adding a delivered file = %d, %v", n, err)
	}
	bad := f1
	bad.ExternalID = "SYNTHF-4"
	bad.Synthetic = false
	if _, err := s.InboxAdd(ctx, tenantA, prov, []claimstore.InboxFile{bad}, t0); !errors.Is(err, claims.ErrInvalid) {
		t.Fatalf("non-synthetic inbox file: %v", err)
	}
	bad = f1
	bad.ExternalID = "SYNTH F;4"
	if _, err := s.InboxAdd(ctx, tenantA, prov, []claimstore.InboxFile{bad}, t0); !errors.Is(err, claims.ErrInvalid) {
		t.Fatalf("bad external id: %v", err)
	}
	if _, err := s.InboxAdd(ctx, tenantA, "Bad Provider", nil, t0); !errors.Is(err, claims.ErrInvalid) {
		t.Fatalf("bad provider: %v", err)
	}
}
