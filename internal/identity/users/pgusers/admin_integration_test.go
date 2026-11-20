package pgusers

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/identity/users"
)

func TestStaffAdminOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setupUsersDB(ctx, t)
	s := New(fx.pool)
	id := newTestUUID(t)
	u := syntheticUser(fx.tenantA, id, "synth.invitee@example.test")
	u.MFAEnabled, u.TOTPSecretEnc = false, nil
	if err := s.Create(ctx, u); err != nil {
		t.Fatalf("Create: %v", err)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	code := "SYNTH-CODE-1"
	hash := users.HashSetupCode(fx.tenantA, id, code)
	inv := users.Invite{ID: newTestUUID(t), TenantID: fx.tenantA, UserID: id, CodeHash: hash, CreatedAt: now, ExpiresAt: now.Add(users.InviteTTL)}
	if err := s.AddInvite(ctx, inv); err != nil {
		t.Fatalf("AddInvite: %v", err)
	}
	if ok, err := s.CheckInvite(ctx, fx.tenantA, id, hash, now); err != nil || !ok {
		t.Fatalf("CheckInvite = %v, %v", ok, err)
	}
	if ok, _ := s.CheckInvite(ctx, fx.tenantB, id, hash, now); ok {
		t.Fatal("another clinic matched the code")
	}
	if ok, _ := s.CheckInvite(ctx, fx.tenantA, id, hash, now.Add(users.InviteTTL)); ok {
		t.Fatal("an expired code matched")
	}
	// A new code replaces the old one.
	hash2 := users.HashSetupCode(fx.tenantA, id, "SYNTH-CODE-2")
	inv2 := inv
	inv2.ID, inv2.CodeHash = newTestUUID(t), hash2
	if err := s.AddInvite(ctx, inv2); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.CheckInvite(ctx, fx.tenantA, id, hash, now); ok {
		t.Fatal("a replaced code still matched")
	}
	if err := s.UseInvite(ctx, fx.tenantA, id, hash2, now); err != nil {
		t.Fatalf("UseInvite: %v", err)
	}
	if err := s.UseInvite(ctx, fx.tenantA, id, hash2, now); !errors.Is(err, users.ErrInviteInvalid) {
		t.Fatalf("second UseInvite = %v", err)
	}
	if err := s.CompleteEnrollment(ctx, fx.tenantA, id, "SYNTH-hash", []byte{1, 2, 3}); err != nil {
		t.Fatalf("CompleteEnrollment: %v", err)
	}
	if err := s.CompleteEnrollment(ctx, fx.tenantA, id, "SYNTH-hash", []byte{1, 2, 3}); !errors.Is(err, users.ErrNotEnrolling) {
		t.Fatalf("second CompleteEnrollment = %v", err)
	}
	got, _ := s.Get(ctx, fx.tenantA, id)
	if !got.MFAEnabled || got.PasswordHash != "SYNTH-hash" {
		t.Fatal("enrollment did not take")
	}
	if err := s.ResetSecondFactor(ctx, fx.tenantA, id); err != nil {
		t.Fatal(err)
	}
	at := now
	if err := s.SetDisabled(ctx, fx.tenantA, id, &at); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, fx.tenantA, id)
	if got.MFAEnabled || got.TOTPSecretEnc != nil || got.DisabledAt == nil {
		t.Fatal("reset or disable did not take")
	}
	if err := s.SetDisabled(ctx, fx.tenantB, id, nil); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("enable from another clinic = %v", err)
	}
	if list, err := s.ListByTenant(ctx, fx.tenantA); err != nil || len(list) == 0 {
		t.Fatalf("ListByTenant = %d, %v", len(list), err)
	}
}
