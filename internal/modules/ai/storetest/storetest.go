// Package storetest checks an ai.Store against the contract, so the memory
// store and the PostgreSQL store behave alike. Every record it writes is
// synthetic, and the sealed outputs hold made-up bytes, not ciphertext.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/ai"
)

// fake stands in for a sealed value: long enough to pass the stores'
// length checks, and plainly not ciphertext.
func fake(s string) []byte { return []byte(s + strings.Repeat(".", 32)) }

func uuid(t *testing.T) string {
	t.Helper()
	v, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Run checks s with two tenants that already exist wherever s needs them.
func Run(t *testing.T, s ai.Store, tenantA, tenantB string) {
	ctx := context.Background()
	t0 := time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)
	alice, bob := uuid(t), uuid(t)
	hash := strings.Repeat("a", 64)

	req := func(tenant, actor string, at time.Time) ai.RequestRow {
		return ai.RequestRow{ID: uuid(t), TenantID: tenant, ActionID: "synthmod.summary", ActorID: actor,
			SubjectType: "synthmod", SubjectID: "SYNTH-subject-1", Status: ai.StatusQueued, InputSHA256: hash,
			CreatedAt: at, Synthetic: true}
	}

	r1 := req(tenantA, alice, t0)
	if err := s.Insert(ctx, r1); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Insert(ctx, r1); err == nil {
		t.Fatal("Insert twice succeeded")
	}
	bad := req(tenantA, alice, t0)
	bad.Status = ai.StatusReady
	if err := s.Insert(ctx, bad); err == nil {
		t.Fatal("Insert of a ready row succeeded")
	}
	got, err := s.Get(ctx, tenantA, r1.ID)
	if err != nil || got.Status != ai.StatusQueued || got.ActorID != alice || got.InputSHA256 != hash || !got.Synthetic ||
		!got.CreatedAt.Equal(t0) || got.SubjectID != "SYNTH-subject-1" || got.SubjectType != "synthmod" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if _, err := s.Get(ctx, tenantB, r1.ID); !errors.Is(err, ai.ErrStoreNotFound) {
		t.Fatalf("Get from the other tenant: %v", err)
	}
	if _, err := s.Get(ctx, tenantA, uuid(t)); !errors.Is(err, ai.ErrStoreNotFound) {
		t.Fatalf("Get missing: %v", err)
	}

	// Counts: by actor, by tenant, and the time window.
	r2 := req(tenantA, bob, t0.Add(time.Minute))
	old := req(tenantA, alice, t0.Add(-2*time.Hour))
	other := req(tenantB, alice, t0)
	for _, r := range []ai.RequestRow{r2, old, other} {
		if err := s.Insert(ctx, r); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}
	since := t0.Add(-time.Hour)
	if n, err := s.CountSince(ctx, tenantA, alice, since); err != nil || n != 1 {
		t.Fatalf("CountSince alice = %d, %v", n, err)
	}
	if n, err := s.CountSince(ctx, tenantA, "", since); err != nil || n != 2 {
		t.Fatalf("CountSince tenant = %d, %v", n, err)
	}
	if n, err := s.CountPending(ctx, tenantA); err != nil || n != 3 {
		t.Fatalf("CountPending = %d, %v", n, err)
	}

	// Start, Finish ready with an output.
	if err := s.Finish(ctx, tenantA, r1.ID, ai.Finish{Status: ai.StatusFailed, Code: "timeout", At: t0}); !errors.Is(err, ai.ErrStoreConflict) {
		t.Fatalf("Finish while queued: %v", err)
	}
	if err := s.Start(ctx, tenantB, r1.ID, t0); err == nil {
		t.Fatal("Start from the other tenant succeeded")
	}
	if err := s.Start(ctx, tenantA, r1.ID, t0.Add(time.Second)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := s.Start(ctx, tenantA, r1.ID, t0); !errors.Is(err, ai.ErrStoreConflict) {
		t.Fatalf("Start twice: %v", err)
	}
	exp := t0.Add(time.Hour)
	out := &ai.OutputRow{TenantID: tenantA, RequestID: r1.ID, OutputEnc: fake("synth-output"), ExpiresAt: exp}
	if err := s.Finish(ctx, tenantA, r1.ID, ai.Finish{Status: ai.StatusReady, At: t0}); err == nil {
		t.Fatal("Finish ready without an output succeeded")
	}
	f := ai.Finish{Status: ai.StatusReady, Backend: "fake", ModelID: "SYNTH-model", ModelSHA256: hash,
		OutputSHA256: strings.Repeat("b", 64), TokensIn: 12, TokensOut: 3, At: t0.Add(2 * time.Second), Output: out}
	if err := s.Finish(ctx, tenantA, r1.ID, f); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	got, err = s.Get(ctx, tenantA, r1.ID)
	if err != nil || got.Status != ai.StatusReady || got.TokensIn != 12 || got.TokensOut != 3 || got.ModelID != "SYNTH-model" ||
		got.Backend != "fake" || got.OutputSHA256 != strings.Repeat("b", 64) || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("after Finish = %+v, %v", got, err)
	}
	o, err := s.Output(ctx, tenantA, r1.ID)
	if err != nil || !bytes.Equal(o.OutputEnc, out.OutputEnc) || !o.ExpiresAt.Equal(exp) || o.RequestID != r1.ID {
		t.Fatalf("Output = %v, %v", o, err)
	}
	if _, err := s.Output(ctx, tenantB, r1.ID); !errors.Is(err, ai.ErrStoreNotFound) {
		t.Fatalf("Output from the other tenant: %v", err)
	}
	if _, err := s.Output(ctx, tenantA, r2.ID); !errors.Is(err, ai.ErrStoreNotFound) {
		t.Fatalf("Output of a queued request: %v", err)
	}

	// Finish failed: no output.
	if err := s.Start(ctx, tenantA, r2.ID, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, tenantA, r2.ID, ai.Finish{Status: ai.StatusFailed, Code: "invalid_output", At: t0}); err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if got, _ := s.Get(ctx, tenantA, r2.ID); got.Status != ai.StatusFailed || got.Code != "invalid_output" {
		t.Fatalf("failed row = %+v", got)
	}

	// Decide: only on a ready row, only a known decision.
	if err := s.Decide(ctx, tenantA, r2.ID, ai.DecisionUsed, t0); !errors.Is(err, ai.ErrStoreConflict) {
		t.Fatalf("Decide on failed: %v", err)
	}
	if err := s.Decide(ctx, tenantA, r1.ID, "applied", t0); err == nil {
		t.Fatal("unknown decision accepted")
	}
	if err := s.Decide(ctx, tenantB, r1.ID, ai.DecisionUsed, t0); err == nil {
		t.Fatal("Decide from the other tenant succeeded")
	}
	if err := s.Decide(ctx, tenantA, r1.ID, ai.DecisionEdited, t0.Add(3*time.Second)); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got, _ := s.Get(ctx, tenantA, r1.ID); got.Status != ai.StatusEdited || got.Decision != ai.DecisionEdited || got.DecidedAt == nil {
		t.Fatalf("decided row = %+v", got)
	}
	if err := s.Decide(ctx, tenantA, r1.ID, ai.DecisionUsed, t0); !errors.Is(err, ai.ErrStoreConflict) {
		t.Fatalf("Decide twice: %v", err)
	}

	// A second ready row that will expire.
	r3 := req(tenantA, alice, t0.Add(2*time.Minute))
	if err := s.Insert(ctx, r3); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(ctx, tenantA, r3.ID, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, tenantA, r3.ID, ai.Finish{Status: ai.StatusReady, At: t0, OutputSHA256: hash,
		Output: &ai.OutputRow{TenantID: tenantA, RequestID: r3.ID, OutputEnc: fake("synth-output-3"), ExpiresAt: t0.Add(10 * time.Minute)}}); err != nil {
		t.Fatal(err)
	}

	// Purge before expiry: the decided output is blanked; the stale
	// queued row (old) fails with timeout; r3 stays ready.
	n, err := s.Purge(ctx, tenantA, t0.Add(5*time.Minute), t0.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Purge = %d, %v", n, err)
	}
	if o, _ := s.Output(ctx, tenantA, r1.ID); len(o.OutputEnc) != 0 {
		t.Fatal("decided output not blanked")
	}
	if o, _ := s.Output(ctx, tenantA, r3.ID); len(o.OutputEnc) == 0 {
		t.Fatal("live output blanked")
	}
	if got, _ := s.Get(ctx, tenantA, old.ID); got.Status != ai.StatusFailed || got.Code != "timeout" {
		t.Fatalf("stale row = %+v", got)
	}
	if got, _ := s.Get(ctx, tenantB, other.ID); got.Status != ai.StatusQueued {
		t.Fatalf("the other tenant's row changed: %+v", got)
	}
	// After expiry: r3 is expired and blanked.
	n, err = s.Purge(ctx, tenantA, t0.Add(11*time.Minute), t0.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Purge after expiry = %d, %v", n, err)
	}
	if got, _ := s.Get(ctx, tenantA, r3.ID); got.Status != ai.StatusExpired {
		t.Fatalf("expired row = %+v", got)
	}
	if o, _ := s.Output(ctx, tenantA, r3.ID); len(o.OutputEnc) != 0 {
		t.Fatal("expired output not blanked")
	}
	if n, _ := s.Purge(ctx, tenantA, t0.Add(12*time.Minute), t0.Add(-time.Hour)); n != 0 {
		t.Fatalf("second purge blanked %d", n)
	}
	if n, err := s.CountPending(ctx, tenantA); err != nil || n != 0 {
		t.Fatalf("pending after purge = %d, %v", n, err)
	}
}
