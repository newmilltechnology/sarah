package availpg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling/availability"
)

// failPool reports if Begin is ever called. Unit tests that must not touch the
// database use it so an accidental call fails the test instead of reaching a
// server.
type failPool struct {
	called bool
}

func (p *failPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.called = true
	return nil, errors.New("availpg test: pool must not be called")
}

// fakeTx implements only the transaction calls these tests reach. The embedded
// pgx.Tx supplies the rest of the interface without needing a real connection.
type fakeTx struct {
	pgx.Tx
	err error
}

func (t *fakeTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "set_config") {
		return pgconn.CommandTag{}, nil
	}
	return pgconn.CommandTag{}, t.err
}

func (t *fakeTx) Rollback(ctx context.Context) error {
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

const (
	tenantID    = "11111111-1111-4111-8111-111111111111"
	clinicianID = "22222222-2222-4222-8222-222222222222"
)

func TestNewRejectsNilPool(t *testing.T) {
	store, err := New(nil)
	if !errors.Is(err, ErrMissingPool) {
		t.Fatalf("New(nil) error = %v; want ErrMissingPool", err)
	}
	if store != nil {
		t.Fatal("New(nil) returned a non-nil Store")
	}
}

func TestAddRuleRefusesInvalidInputsWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	validStart := "09:00"
	validEnd := "17:00"
	tests := []struct {
		name string
		rule availability.WeeklyRule
	}{
		{"weekday below 0", availability.WeeklyRule{Weekday: time.Weekday(-1), Start: validStart, End: validEnd}},
		{"weekday above 6", availability.WeeklyRule{Weekday: time.Weekday(7), Start: validStart, End: validEnd}},
		{"unpadded hour", availability.WeeklyRule{Weekday: time.Monday, Start: "9:00", End: validEnd}},
		{"hour 24", availability.WeeklyRule{Weekday: time.Monday, Start: validStart, End: "24:00"}},
		{"minute 60", availability.WeeklyRule{Weekday: time.Monday, Start: validStart, End: "17:60"}},
		{"empty start", availability.WeeklyRule{Weekday: time.Monday, Start: "", End: validEnd}},
		{"dash for colon", availability.WeeklyRule{Weekday: time.Monday, Start: "09-00", End: validEnd}},
		{"no separator", availability.WeeklyRule{Weekday: time.Monday, Start: "0900", End: validEnd}},
		{"space padded hour", availability.WeeklyRule{Weekday: time.Monday, Start: " 9:00", End: validEnd}},
		{"seconds appended", availability.WeeklyRule{Weekday: time.Monday, Start: validStart, End: "17:00:00"}},
		{"end equals start", availability.WeeklyRule{Weekday: time.Monday, Start: "17:00", End: "17:00"}},
		{"end before start", availability.WeeklyRule{Weekday: time.Monday, Start: "17:00", End: "09:00"}},
	}
	for _, tc := range tests {
		if err := store.AddRule(context.Background(), tenantID, clinicianID, tc.rule); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: AddRule error = %v; want ErrInvalid", tc.name, err)
		}
	}
	if pool.called {
		t.Fatal("AddRule(invalid rules) called the pool")
	}
}

func TestAddRuleRefusesNonUUIDIDsWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	valid := availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "17:00"}
	if err := store.AddRule(context.Background(), "not-a-uuid", clinicianID, valid); !errors.Is(err, ErrInvalid) {
		t.Errorf("AddRule(non-uuid tenant) error = %v; want ErrInvalid", err)
	}
	if err := store.AddRule(context.Background(), tenantID, "not-a-uuid", valid); !errors.Is(err, ErrInvalid) {
		t.Errorf("AddRule(non-uuid clinician) error = %v; want ErrInvalid", err)
	}
	if pool.called {
		t.Fatal("AddRule(non-uuid ids) called the pool")
	}
}

func TestAddExceptionRefusesInvalidInputsWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	start := time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		exception availability.Exception
	}{
		{"unknown kind", availability.Exception{Start: start, End: end, Kind: availability.ExceptionKind(42)}},
		{"end equals start", availability.Exception{Start: start, End: start, Kind: availability.Off}},
		{"end before start", availability.Exception{Start: end, End: start, Kind: availability.Extra}},
	}
	for _, tc := range tests {
		if err := store.AddException(context.Background(), tenantID, clinicianID, tc.exception); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: AddException error = %v; want ErrInvalid", tc.name, err)
		}
	}
	if pool.called {
		t.Fatal("AddException(invalid exceptions) called the pool")
	}
}

func TestAddExceptionRefusesNonUUIDIDsWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	valid := availability.Exception{
		Start: time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC),
		End:   time.Date(2026, time.November, 2, 11, 0, 0, 0, time.UTC),
		Kind:  availability.Off,
	}
	if err := store.AddException(context.Background(), "not-a-uuid", clinicianID, valid); !errors.Is(err, ErrInvalid) {
		t.Errorf("AddException(non-uuid tenant) error = %v; want ErrInvalid", err)
	}
	if err := store.AddException(context.Background(), tenantID, "not-a-uuid", valid); !errors.Is(err, ErrInvalid) {
		t.Errorf("AddException(non-uuid clinician) error = %v; want ErrInvalid", err)
	}
	if pool.called {
		t.Fatal("AddException(non-uuid ids) called the pool")
	}
}

func TestRulesRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rules, err := store.Rules(context.Background(), "not-a-uuid", clinicianID)
	if err != nil {
		t.Errorf("Rules(non-uuid tenant) error = %v; want nil", err)
	}
	if rules != nil {
		t.Error("Rules(non-uuid tenant) returned a slice")
	}
	rules, err = store.Rules(context.Background(), tenantID, "not-a-uuid")
	if err != nil {
		t.Errorf("Rules(non-uuid clinician) error = %v; want nil", err)
	}
	if rules != nil {
		t.Error("Rules(non-uuid clinician) returned a slice")
	}
	if pool.called {
		t.Fatal("Rules(non-uuid ids) called the pool")
	}
}

func TestExceptionsRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	from := time.Date(2026, time.November, 2, 9, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.November, 2, 17, 0, 0, 0, time.UTC)
	exceptions, err := store.Exceptions(context.Background(), "not-a-uuid", clinicianID, from, to)
	if err != nil {
		t.Errorf("Exceptions(non-uuid tenant) error = %v; want nil", err)
	}
	if exceptions != nil {
		t.Error("Exceptions(non-uuid tenant) returned a slice")
	}
	exceptions, err = store.Exceptions(context.Background(), tenantID, "not-a-uuid", from, to)
	if err != nil {
		t.Errorf("Exceptions(non-uuid clinician) error = %v; want nil", err)
	}
	if exceptions != nil {
		t.Error("Exceptions(non-uuid clinician) returned a slice")
	}
	if pool.called {
		t.Fatal("Exceptions(non-uuid ids) called the pool")
	}
}

func TestAddRuleDatabaseErrorHasSQLSTATEWithoutRowDetail(t *testing.T) {
	detail := "SYNTH-failing-row-detail"
	pool := &pgErrPool{tx: &fakeTx{err: &pgconn.PgError{
		Code:   "23514",
		Detail: detail,
	}}}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rule := availability.WeeklyRule{Weekday: time.Monday, Start: "09:00", End: "17:00"}
	err = store.AddRule(context.Background(), tenantID, clinicianID, rule)
	if err == nil {
		t.Fatal("AddRule returned nil for a failing transaction")
	}
	if err.Error() != "availpg: insert availability rule (SQLSTATE 23514)" {
		t.Fatalf("AddRule error = %q; want the fixed message with SQLSTATE 23514", err.Error())
	}
	if strings.Contains(err.Error(), detail) {
		t.Fatal("AddRule error carries the PostgreSQL Detail row")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		t.Fatal("AddRule error chain still reaches *pgconn.PgError")
	}
}
