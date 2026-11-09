package session

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMemoryStoreNeverHoldsRawToken(t *testing.T) {
	c := &fakeClock{now: testStart}
	m := newTestManager(c)

	var tokens []string
	for _, who := range [][2]string{
		{tenantA, "SYNTH-user-1"},
		{tenantA, "SYNTH-user-2"},
		{tenantB, "SYNTH-user-1"},
	} {
		token, err := m.Start(testCtx, who[0], who[1])
		if err != nil {
			t.Fatalf("Start returned error: %v", err)
		}
		tokens = append(tokens, token)
	}

	sessions := m.Store.(*MemoryStore).Sessions()
	if len(sessions) != len(tokens) {
		t.Fatalf("store holds %d sessions, want %d", len(sessions), len(tokens))
	}
	hashes := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		hashes[HashToken(token)] = true
	}
	for _, s := range sessions {
		for _, token := range tokens {
			for _, field := range []string{s.ID, s.TenantID, s.UserID} {
				if field == token {
					t.Errorf("stored field %q equals the raw token", field)
				}
				if strings.Contains(field, token) {
					t.Errorf("stored field %q contains the raw token", field)
				}
			}
		}
		if !hashes[s.ID] {
			t.Errorf("session ID %q is not the hash of any issued token", s.ID)
		}
		if s.RevokedAt != nil {
			t.Errorf("session %s has RevokedAt set before any logout", s.ID)
		}
		if !s.CreatedAt.Equal(testStart) || !s.LastSeenAt.Equal(testStart) {
			t.Errorf("session %s timestamps = %v/%v, want %v", s.ID, s.CreatedAt, s.LastSeenAt, testStart)
		}
	}
}

func TestMemoryStoreConcurrentUse(t *testing.T) {
	store := NewMemoryStore()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := HashToken(strconv.Itoa(n))
			for j := 0; j < 25; j++ {
				_ = store.Create(testCtx, Session{
					ID:         id,
					TenantID:   tenantA,
					UserID:     "SYNTH-user-" + strconv.Itoa(n),
					CreatedAt:  testStart,
					LastSeenAt: testStart,
				})
				_, _ = store.Get(testCtx, tenantA, id)
				_ = store.Touch(testCtx, tenantA, id, testStart.Add(time.Duration(j)*time.Second))
				_ = store.Revoke(testCtx, tenantA, id, testStart)
				_ = store.RevokeAllForUser(testCtx, tenantA, "SYNTH-user-1", testStart)
				_ = store.Sessions()
			}
		}(i)
	}
	wg.Wait()
}

func TestMemoryStoreScopesByTenant(t *testing.T) {
	store := NewMemoryStore()
	id := HashToken("SYNTH-token-scoped")
	s := Session{
		ID:         id,
		TenantID:   tenantA,
		UserID:     "SYNTH-user-1",
		CreatedAt:  testStart,
		LastSeenAt: testStart,
	}
	if err := store.Create(testCtx, s); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.Get(testCtx, tenantB, id); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("Get under tenant B returned %v; want ErrInvalidSession", err)
	}
	if err := store.Touch(testCtx, tenantB, id, testStart.Add(time.Minute)); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("Touch under tenant B returned %v; want ErrInvalidSession", err)
	}
	if err := store.Revoke(testCtx, tenantB, id, testStart.Add(time.Minute)); err != nil {
		t.Errorf("Revoke under tenant B returned %v; want nil", err)
	}
	stored, err := store.Get(testCtx, tenantA, id)
	if err != nil {
		t.Fatalf("Get under tenant A: %v", err)
	}
	if stored.RevokedAt != nil {
		t.Errorf("Revoke under tenant B changed tenant A's session")
	}
	if stored.LastSeenAt != testStart {
		t.Errorf("Touch under tenant B changed tenant A's LastSeenAt to %v", stored.LastSeenAt)
	}
	if err := store.Revoke(testCtx, tenantA, id, testStart.Add(2*time.Minute)); err != nil {
		t.Fatalf("Revoke under tenant A: %v", err)
	}
	stored, err = store.Get(testCtx, tenantA, id)
	if err != nil {
		t.Fatalf("Get after Revoke: %v", err)
	}
	if stored.RevokedAt == nil || !stored.RevokedAt.Equal(testStart.Add(2*time.Minute)) {
		t.Errorf("RevokedAt = %v; want %v", stored.RevokedAt, testStart.Add(2*time.Minute))
	}
}

func TestMemoryStoreAddMFAFailure(t *testing.T) {
	store := NewMemoryStore()
	id := HashToken("SYNTH-mfa-failure-token")
	s := Session{
		ID:         id,
		TenantID:   tenantA,
		UserID:     "SYNTH-user-1",
		CreatedAt:  testStart,
		LastSeenAt: testStart,
	}
	if err := store.Create(testCtx, s); err != nil {
		t.Fatalf("Create: %v", err)
	}

	for want := 1; want <= 3; want++ {
		n, err := store.AddMFAFailure(testCtx, tenantA, id)
		if err != nil || n != want {
			t.Fatalf("AddMFAFailure count %d = %d, %v; want %d, nil", want, n, err, want)
		}
	}

	if n, err := store.AddMFAFailure(testCtx, tenantB, id); !errors.Is(err, ErrInvalidSession) || n != 0 {
		t.Errorf("AddMFAFailure other clinic = %d, %v; want 0, ErrInvalidSession", n, err)
	}
	if n, err := store.AddMFAFailure(testCtx, tenantA, id); err != nil || n != 4 {
		t.Errorf("AddMFAFailure tenant A after other clinic = %d, %v; want 4, nil", n, err)
	}

	if err := store.Revoke(testCtx, tenantA, id, testStart.Add(time.Minute)); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if n, err := store.AddMFAFailure(testCtx, tenantA, id); !errors.Is(err, ErrInvalidSession) || n != 0 {
		t.Errorf("AddMFAFailure revoked session = %d, %v; want 0, ErrInvalidSession", n, err)
	}

	unknown := HashToken("SYNTH-unknown-session")
	if n, err := store.AddMFAFailure(testCtx, tenantA, unknown); !errors.Is(err, ErrInvalidSession) || n != 0 {
		t.Errorf("AddMFAFailure unknown session = %d, %v; want 0, ErrInvalidSession", n, err)
	}
}
