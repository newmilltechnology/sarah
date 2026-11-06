package clientpg

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/clientrecord"
)

// failPool reports if Begin is ever called. Unit tests that must not touch the
// database use it so an accidental call fails the test instead of reaching a
// server.
type failPool struct {
	called bool
}

func (p *failPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.called = true
	return nil, errors.New("clientpg test: pool must not be called")
}

func synthClient(tenantID, clientID string) clientrecord.Client {
	return clientrecord.Client{
		ID:        clientID,
		TenantID:  tenantID,
		LegalName: "SYNTH-Alder Amara",
		Email:     "SYNTH-amara@example.invalid",
		Status:    clientrecord.StatusActive,
		Synthetic: true,
	}
}

func TestNewRejectsNilPool(t *testing.T) {
	store, err := New(nil)
	if !errors.Is(err, ErrMissingPool) {
		t.Fatalf("New(nil) error = %v; want ErrMissingPool", err)
	}
	if store != nil {
		t.Fatal("New(nil) returned a non-nil Store")
	}
}

func TestInsertRefusesNonSyntheticWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
	c.Synthetic = false
	if err := store.Insert(context.Background(), c); !errors.Is(err, clientrecord.ErrInvalidClient) {
		t.Fatalf("Insert(non-synthetic) error = %v; want ErrInvalidClient", err)
	}
	if pool.called {
		t.Fatal("Insert(non-synthetic) called the pool")
	}
}

func TestInsertRefusesInvalidRecordWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "not-a-uuid")
	if err := store.Insert(context.Background(), c); !errors.Is(err, clientrecord.ErrInvalidClient) {
		t.Fatalf("Insert(invalid record) error = %v; want ErrInvalidClient", err)
	}
	if pool.called {
		t.Fatal("Insert(invalid record) called the pool")
	}
}

func TestGetRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c, found, err := store.Get(context.Background(), "11111111-1111-4111-8111-111111111111", "not-a-uuid")
	if err != nil {
		t.Fatalf("Get(non-uuid) error = %v; want nil", err)
	}
	if found {
		t.Fatal("Get(non-uuid) reported found")
	}
	if c.ID != "" || c.TenantID != "" || c.LegalName != "" {
		t.Fatal("Get(non-uuid) returned a non-zero client")
	}
	if pool.called {
		t.Fatal("Get(non-uuid) called the pool")
	}
}
