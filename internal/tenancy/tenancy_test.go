package tenancy

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const validTenantID = "0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7f"

type stubTx struct {
	pgx.Tx
	mu         sync.Mutex
	execSQL    []string
	execArgs   [][]any
	execErr    error
	committed  bool
	rolledBack bool
}

func (s *stubTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.execSQL = append(s.execSQL, sql)
	s.execArgs = append(s.execArgs, args)
	return pgconn.CommandTag{}, s.execErr
}

func (s *stubTx) Commit(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.committed = true
	return nil
}

func (s *stubTx) Rollback(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.committed {
		return pgx.ErrTxClosed
	}
	s.rolledBack = true
	return nil
}

type stubPool struct {
	beginErr error
	tx       *stubTx
	begins   int
}

func (p *stubPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.begins++
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	return p.tx, nil
}

func TestWithTenantRejectsInvalidUUID(t *testing.T) {
	invalid := []string{
		"",
		"not-a-uuid",
		"SYNTH-tenant",
		"0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7",
		"0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7f0",
		"0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7g",
		"0f2e4a5e1d6c4a7b8f3e2a1b0c9d8e7f ",
		"0f2e4a5e_1d6c_4a7b_8f3e_2a1b0c9d8e7f",
	}
	for _, tenantID := range invalid {
		fnCalled := false
		err := WithTenant(context.Background(), nil, tenantID, func(ctx context.Context, tx pgx.Tx) error {
			fnCalled = true
			return nil
		})
		if !errors.Is(err, ErrInvalidTenantID) {
			t.Errorf("WithTenant(%q) err = %v, want ErrInvalidTenantID", tenantID, err)
		}
		if fnCalled {
			t.Errorf("WithTenant(%q) ran fn", tenantID)
		}
	}
}

func TestWithTenantAcceptsValidUUIDAndReachesTransaction(t *testing.T) {
	beginErr := errors.New("SYNTH begin failure")
	pool := &stubPool{beginErr: beginErr}
	fnCalled := false
	err := WithTenant(context.Background(), pool, validTenantID, func(ctx context.Context, tx pgx.Tx) error {
		fnCalled = true
		return nil
	})
	if !errors.Is(err, beginErr) {
		t.Errorf("WithTenant err = %v, want begin error %v", err, beginErr)
	}
	if pool.begins != 1 {
		t.Errorf("pool.Begin called %d times, want 1", pool.begins)
	}
	if fnCalled {
		t.Error("WithTenant ran fn despite the begin error")
	}
}

func TestWithTenantSetsTenantAndCommits(t *testing.T) {
	tx := &stubTx{}
	pool := &stubPool{tx: tx}
	var gotTx pgx.Tx
	calls := 0
	err := WithTenant(context.Background(), pool, validTenantID, func(ctx context.Context, tx pgx.Tx) error {
		calls++
		gotTx = tx
		return nil
	})
	if err != nil {
		t.Fatalf("WithTenant: %v", err)
	}
	if calls != 1 {
		t.Errorf("fn called %d times, want 1", calls)
	}
	if gotTx != tx {
		t.Error("fn did not receive the transaction")
	}
	if pool.begins != 1 {
		t.Errorf("pool.Begin called %d times, want 1", pool.begins)
	}
	if len(tx.execSQL) != 1 {
		t.Fatalf("executed %d statements, want 1: %v", len(tx.execSQL), tx.execSQL)
	}
	if tx.execSQL[0] != "SELECT set_config('app.tenant_id', $1, true)" {
		t.Errorf("executed %q, want the transaction-local set_config form", tx.execSQL[0])
	}
	if len(tx.execArgs[0]) != 1 || tx.execArgs[0][0] != validTenantID {
		t.Errorf("set_config args = %v, want the tenant id as a bind parameter", tx.execArgs[0])
	}
	if !tx.committed {
		t.Error("transaction was not committed")
	}
	if tx.rolledBack {
		t.Error("transaction was rolled back after a successful commit")
	}
}

func TestWithTenantRollsBackWhenFnFails(t *testing.T) {
	tx := &stubTx{}
	pool := &stubPool{tx: tx}
	fnErr := errors.New("SYNTH fn failure")
	err := WithTenant(context.Background(), pool, validTenantID, func(ctx context.Context, tx pgx.Tx) error {
		return fnErr
	})
	if !errors.Is(err, fnErr) {
		t.Errorf("WithTenant err = %v, want fn error %v", err, fnErr)
	}
	if tx.committed {
		t.Error("transaction was committed despite the fn error")
	}
	if !tx.rolledBack {
		t.Error("transaction was not rolled back after the fn error")
	}
}

func TestWithTenantRollsBackWhenSetConfigFails(t *testing.T) {
	tx := &stubTx{execErr: errors.New("SYNTH exec failure")}
	pool := &stubPool{tx: tx}
	fnCalled := false
	err := WithTenant(context.Background(), pool, validTenantID, func(ctx context.Context, tx pgx.Tx) error {
		fnCalled = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "SYNTH exec failure") {
		t.Errorf("WithTenant err = %v, want set_config error", err)
	}
	if fnCalled {
		t.Error("WithTenant ran fn despite the set_config error")
	}
	if tx.committed || !tx.rolledBack {
		t.Errorf("committed = %v, rolledBack = %v, want no commit and a rollback", tx.committed, tx.rolledBack)
	}
}
