package clientpg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/tenancy"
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

// fakeTx implements only the transaction calls these tests reach. The embedded
// pgx.Tx supplies the rest of the interface without needing a real connection.
type fakeTx struct {
	pgx.Tx
	err        error
	statements []string
}

func (t *fakeTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	t.statements = append(t.statements, sql)
	if strings.Contains(sql, "set_config") {
		return pgconn.CommandTag{}, nil
	}
	return pgconn.CommandTag{}, t.err
}

func (t *fakeTx) Rollback(ctx context.Context) error {
	return nil
}

func (t *fakeTx) Commit(ctx context.Context) error {
	return nil
}

// pgErrPool is a fake pool whose transaction returns a PostgreSQL error.
type pgErrPool struct {
	tx     pgx.Tx
	called bool
}

func (p *pgErrPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.called = true
	return p.tx, nil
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

func TestUpdateDetailsRefusesInvalidRecordWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
	c.LegalName = ""
	ok, err := store.UpdateDetails(context.Background(), c)
	if !errors.Is(err, clientrecord.ErrInvalidClient) {
		t.Fatalf("UpdateDetails(invalid record) error = %v; want ErrInvalidClient", err)
	}
	if ok {
		t.Fatal("UpdateDetails(invalid record) reported true")
	}
	if pool.called {
		t.Fatal("UpdateDetails(invalid record) called the pool")
	}
}

func TestUpdateDetailsZeroClientRowsLeavesPrefsAndContactUntouched(t *testing.T) {
	tx := &fakeTx{}
	pool := &pgErrPool{tx: tx}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
	ok, err := store.UpdateDetails(context.Background(), c)
	if err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}
	if ok {
		t.Fatal("UpdateDetails reported true when the clients row matched zero rows")
	}

	clientUpdates := 0
	for _, stmt := range tx.statements {
		if strings.Contains(stmt, "UPDATE clients") {
			clientUpdates++
			if !strings.Contains(stmt, "status <> 'archived'") {
				t.Errorf("UPDATE clients does not refuse archived rows: %q", stmt)
			}
		}
		if strings.Contains(stmt, "client_contact_prefs") || strings.Contains(stmt, "client_emergency_contacts") {
			t.Errorf("UpdateDetails touched prefs or emergency contact after zero client rows: %q", stmt)
		}
	}
	if clientUpdates != 1 {
		t.Errorf("UPDATE clients statements = %d; want 1", clientUpdates)
	}
}

func TestUpdateDetailsRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "not-a-uuid")
	ok, err := store.UpdateDetails(context.Background(), c)
	if !errors.Is(err, clientrecord.ErrInvalidClient) {
		t.Fatalf("UpdateDetails(non-uuid) error = %v; want ErrInvalidClient", err)
	}
	if ok {
		t.Fatal("UpdateDetails(non-uuid) reported true")
	}
	if pool.called {
		t.Fatal("UpdateDetails(non-uuid) called the pool")
	}
}

func TestListRejectsNonUUIDTenantWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	clients, err := store.List(context.Background(), "not-a-uuid")
	if !errors.Is(err, tenancy.ErrInvalidTenantID) {
		t.Fatalf("List(non-uuid tenant) error = %v; want ErrInvalidTenantID", err)
	}
	if clients != nil {
		t.Fatal("List(non-uuid tenant) returned a slice")
	}
	if pool.called {
		t.Fatal("List(non-uuid tenant) called the pool")
	}
}

func TestSetStatusRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	at := time.Date(2026, time.November, 6, 12, 0, 0, 0, time.UTC)
	ok, err := store.SetStatus(context.Background(),
		"11111111-1111-4111-8111-111111111111", "not-a-uuid",
		clientrecord.StatusActive, clientrecord.StatusArchived, at)
	if err != nil {
		t.Fatalf("SetStatus(non-uuid) error = %v; want nil", err)
	}
	if ok {
		t.Fatal("SetStatus(non-uuid) reported true")
	}
	if pool.called {
		t.Fatal("SetStatus(non-uuid) called the pool")
	}
}

func TestDatabaseErrorHasSQLSTATEWithoutRowDetail(t *testing.T) {
	detail := "SYNTH-failing-row-detail"
	pool := &pgErrPool{tx: &fakeTx{err: &pgconn.PgError{
		Code:   "23514",
		Detail: detail,
	}}}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	c := synthClient("11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
	err = store.Insert(context.Background(), c)
	if err == nil {
		t.Fatal("Insert returned nil for a failing transaction")
	}
	if err.Error() != "clientpg: insert client record (SQLSTATE 23514)" {
		t.Fatalf("Insert error = %q; want the fixed message with SQLSTATE 23514", err.Error())
	}
	if strings.Contains(err.Error(), detail) {
		t.Fatal("Insert error carries the PostgreSQL Detail row")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		t.Fatal("Insert error chain still reaches *pgconn.PgError")
	}
}
