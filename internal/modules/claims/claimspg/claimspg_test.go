package claimspg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/tenancy"
)

// refusingPool fails the test if the store reaches the database.
type refusingPool struct{ t *testing.T }

func (p refusingPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.t.Fatal("the store reached the database")
	return nil, errors.New("unreachable")
}

// brokenPool fails every Begin with a PostgreSQL error carrying row text.
type brokenPool struct{ code string }

func (p brokenPool) Begin(ctx context.Context) (pgx.Tx, error) {
	return nil, &pgconn.PgError{Code: p.code, Detail: "Key (member_id)=(SYNTHM0001) already exists."}
}

func TestNewRefusesNilPool(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrMissingPool) {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalidRecordsNeverReachTheDatabase(t *testing.T) {
	s, _ := New(refusingPool{t})
	ctx := context.Background()
	c := claimfixtures.Claim()
	c.Synthetic = false
	if err := s.InsertClaim(ctx, c); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("InsertClaim: %v", err)
	}
	if _, err := s.UpdateDraft(ctx, c); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("UpdateDraft: %v", err)
	}
	p := claimfixtures.Payer()
	p.PayerID = ""
	if err := s.PutPayer(ctx, p); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("PutPayer: %v", err)
	}
	cv := claimfixtures.Coverage()
	cv.Synthetic = false
	if err := s.PutCoverage(ctx, cv); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("PutCoverage: %v", err)
	}
	if err := s.InsertRemittance(ctx, claims.Remittance{}); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("InsertRemittance: %v", err)
	}
	if _, err := s.SetStatus(ctx, claimfixtures.TenantID, claimfixtures.ClaimID, "x", claims.StatusReady, time.Now()); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("SetStatus: %v", err)
	}
	ready := claimfixtures.Claim()
	ready.Status = claims.StatusReady
	if ok, err := s.UpdateDraft(ctx, ready); ok || err != nil {
		t.Errorf("UpdateDraft of a ready claim = %v, %v", ok, err)
	}
}

func TestBadTenantIsRefusedBeforeTheDatabase(t *testing.T) {
	s, _ := New(refusingPool{t})
	if _, _, err := s.GetClaim(context.Background(), "SYNTH", claimfixtures.ClaimID); !errors.Is(err, tenancy.ErrInvalidTenantID) {
		t.Fatalf("err = %v", err)
	}
}

func TestDatabaseErrorsCarryNoRowText(t *testing.T) {
	s, _ := New(brokenPool{code: "XX000"})
	_, _, err := s.GetClaim(context.Background(), claimfixtures.TenantID, claimfixtures.ClaimID)
	if err == nil || strings.Contains(err.Error(), "SYNTH") || !strings.Contains(err.Error(), "XX000") {
		t.Fatalf("err = %v", err)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		t.Fatal("driver error is reachable")
	}
	s, _ = New(brokenPool{code: "23505"})
	if err := s.PutPayer(context.Background(), claimfixtures.Payer()); !errors.Is(err, claimstore.ErrConflict) {
		t.Fatalf("unique violation = %v", err)
	}
}
