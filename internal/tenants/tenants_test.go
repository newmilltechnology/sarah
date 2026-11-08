package tenants

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/switches"
)

const (
	tenantA = "11111111-1111-1111-1111-111111111111"
	tenantB = "22222222-2222-2222-2222-222222222222"
)

var _ Store = (*MemoryStore)(nil)

func TestMemoryStoreGetAndSaveSwitches(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()

	seed := switches.Tenant{
		ID:           tenantA,
		HIPAACovered: true,
		Switches:     switches.Set{Retention: switches.Lower},
	}
	if err := s.Put(ctx, seed); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, err := s.Get(ctx, tenantA)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != seed {
		t.Errorf("Get = %+v; want %+v", got, seed)
	}

	updated := switches.Set{MFA: switches.Lower, AuditReads: switches.Lower}
	if err := s.SaveSwitches(ctx, tenantA, updated); err != nil {
		t.Fatalf("SaveSwitches: %v", err)
	}

	got, err = s.Get(ctx, tenantA)
	if err != nil {
		t.Fatalf("Get after SaveSwitches: %v", err)
	}
	if got.Switches != updated {
		t.Errorf("switches = %+v; want %+v", got.Switches, updated)
	}
	if !got.HIPAACovered {
		t.Errorf("SaveSwitches moved HIPAACovered to false; want it left true")
	}
}

func TestMemoryStoreSeparateTenants(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	if err := s.Put(ctx, switches.Tenant{ID: tenantA, HIPAACovered: true}); err != nil {
		t.Fatalf("Put A: %v", err)
	}
	if err := s.Put(ctx, switches.Tenant{ID: tenantB}); err != nil {
		t.Fatalf("Put B: %v", err)
	}

	lowered := switches.Set{MinNecessary: switches.Lower}
	if err := s.SaveSwitches(ctx, tenantB, lowered); err != nil {
		t.Fatalf("SaveSwitches B: %v", err)
	}

	a, err := s.Get(ctx, tenantA)
	if err != nil {
		t.Fatalf("Get A: %v", err)
	}
	if a.Switches != switches.Defaults() {
		t.Errorf("tenant A switches = %+v; want all full", a.Switches)
	}
	if !a.HIPAACovered {
		t.Errorf("tenant A HIPAACovered = false; want true")
	}
}

func TestMemoryStoreUnknownAndInvalidIDs(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()

	if _, err := s.Get(ctx, tenantA); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get on an empty store = %v; want ErrNotFound", err)
	}
	if err := s.SaveSwitches(ctx, tenantA, switches.Defaults()); !errors.Is(err, ErrNotFound) {
		t.Errorf("SaveSwitches on an empty store = %v; want ErrNotFound", err)
	}

	badIDs := []string{
		strings.ToUpper("abcdef11-1111-1111-1111-111111111111"),
		"SYNTH-tenant-1",
		"",
		" ",
		tenantA[:len(tenantA)-1],
		"11111111-1111-1111-1111-11111111111g",
	}
	for _, id := range badIDs {
		if err := s.Put(ctx, switches.Tenant{ID: id}); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Put(%q) = %v; want ErrInvalidID", id, err)
		}
		if _, err := s.Get(ctx, id); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Get(%q) = %v; want ErrInvalidID", id, err)
		}
		if err := s.SaveSwitches(ctx, id, switches.Defaults()); !errors.Is(err, ErrInvalidID) {
			t.Errorf("SaveSwitches(%q) = %v; want ErrInvalidID", id, err)
		}
	}
}

func TestMemoryStoreConcurrentUse(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	if err := s.Put(ctx, switches.Tenant{ID: tenantA}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Put(ctx, switches.Tenant{ID: tenantB}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	lowered := switches.Set{MFA: switches.Lower}
	full := switches.Defaults()

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		id := tenantA
		set := lowered
		if i%2 == 0 {
			id = tenantB
			set = full
		}
		wg.Add(1)
		go func(id string, set switches.Set) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := s.SaveSwitches(ctx, id, set); err != nil {
					t.Errorf("SaveSwitches(%s): %v", id, err)
					return
				}
				got, err := s.Get(ctx, id)
				if err != nil {
					t.Errorf("Get(%s): %v", id, err)
					return
				}
				if got.Switches != set {
					t.Errorf("Get(%s) switches = %+v; want %+v", id, got.Switches, set)
					return
				}
			}
		}(id, set)
	}
	wg.Wait()
}
