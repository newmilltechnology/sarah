package session

import (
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
		{"SYNTH-tenant-1", "SYNTH-user-1"},
		{"SYNTH-tenant-1", "SYNTH-user-2"},
		{"SYNTH-tenant-2", "SYNTH-user-1"},
	} {
		token, err := m.Start(who[0], who[1])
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
				_ = store.Create(Session{
					ID:         id,
					TenantID:   "SYNTH-tenant-1",
					UserID:     "SYNTH-user-" + strconv.Itoa(n),
					CreatedAt:  testStart,
					LastSeenAt: testStart,
				})
				_, _ = store.Get(id)
				_ = store.Touch(id, testStart.Add(time.Duration(j)*time.Second))
				_ = store.Revoke(id, testStart)
				_ = store.RevokeAllForUser("SYNTH-tenant-1", "SYNTH-user-1", testStart)
				_ = store.Sessions()
			}
		}(i)
	}
	wg.Wait()
}
