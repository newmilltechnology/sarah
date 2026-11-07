package schedpg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedsvc"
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
	return nil, errors.New("schedpg test: pool must not be called")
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

func synthAppointment(tenantID, apptID, clinicianID, typeID string) scheduling.Appointment {
	start := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	return scheduling.Appointment{
		ID:          apptID,
		TenantID:    tenantID,
		ClinicianID: clinicianID,
		ClientRef:   "22222222-2222-4222-8222-222222222222",
		TypeID:      typeID,
		Start:       start,
		End:         start.Add(time.Hour),
		Status:      scheduling.Booked,
		Synthetic:   true,
		CreatedAt:   start.Add(-72 * time.Hour),
		UpdatedAt:   start.Add(-72 * time.Hour),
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

func TestCreateRefusesNonSyntheticWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := synthAppointment(
		"11111111-1111-4111-8111-111111111111",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"33333333-3333-4333-8333-333333333333",
		"eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
	)
	appt.Synthetic = false
	if err := store.Create(context.Background(), appt); !errors.Is(err, schedsvc.ErrNotSynthetic) {
		t.Fatalf("Create(non-synthetic) error = %v; want ErrNotSynthetic", err)
	}
	if pool.called {
		t.Fatal("Create(non-synthetic) called the pool")
	}
}

func TestCreateRefusesInvalidWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := synthAppointment(
		"11111111-1111-4111-8111-111111111111",
		"not-a-uuid",
		"33333333-3333-4333-8333-333333333333",
		"eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
	)
	if err := store.Create(context.Background(), appt); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create(invalid) error = %v; want ErrInvalid", err)
	}
	if pool.called {
		t.Fatal("Create(invalid) called the pool")
	}
}

func TestUpdateRefusesNonSyntheticWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := synthAppointment(
		"11111111-1111-4111-8111-111111111111",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"33333333-3333-4333-8333-333333333333",
		"eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
	)
	appt.Synthetic = false
	if err := store.Update(context.Background(), appt); !errors.Is(err, schedsvc.ErrNotSynthetic) {
		t.Fatalf("Update(non-synthetic) error = %v; want ErrNotSynthetic", err)
	}
	if pool.called {
		t.Fatal("Update(non-synthetic) called the pool")
	}
}

func TestUpdateRefusesInvalidWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	appt := synthAppointment(
		"11111111-1111-4111-8111-111111111111",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"33333333-3333-4333-8333-333333333333",
		"not-a-uuid",
	)
	if err := store.Update(context.Background(), appt); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Update(invalid) error = %v; want ErrInvalid", err)
	}
	if pool.called {
		t.Fatal("Update(invalid) called the pool")
	}
}

func TestGetRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tenant := "11111111-1111-4111-8111-111111111111"
	for _, apptID := range []string{"not-a-uuid", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa"} {
		appt, found, err := store.Get(context.Background(), tenant, apptID)
		if err != nil {
			t.Fatalf("Get(%q) error = %v; want nil", apptID, err)
		}
		if found {
			t.Fatalf("Get(%q) reported found", apptID)
		}
		if appt.ID != "" || appt.TenantID != "" {
			t.Fatalf("Get(%q) returned a non-zero appointment", apptID)
		}
	}

	appt, found, err := store.Get(context.Background(), "not-a-uuid", tenant)
	if err != nil {
		t.Fatalf("Get(non-uuid tenant) error = %v; want nil", err)
	}
	if found {
		t.Fatal("Get(non-uuid tenant) reported found")
	}
	if appt.ID != "" || appt.TenantID != "" {
		t.Fatal("Get(non-uuid tenant) returned a non-zero appointment")
	}

	if pool.called {
		t.Fatal("Get(non-uuid) called the pool")
	}
}

func TestListForClinicianRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	from := time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	appts, err := store.ListForClinician(context.Background(), "not-a-uuid", "", from, to)
	if err != nil {
		t.Fatalf("ListForClinician(non-uuid tenant) error = %v; want nil", err)
	}
	if appts == nil {
		t.Fatal("ListForClinician(non-uuid tenant) returned nil; want an empty slice")
	}
	if len(appts) != 0 {
		t.Fatalf("ListForClinician(non-uuid tenant) returned %d appointments; want 0", len(appts))
	}

	appts, err = store.ListForClinician(
		context.Background(), "11111111-1111-4111-8111-111111111111", "not-a-uuid", from, to,
	)
	if err != nil {
		t.Fatalf("ListForClinician(non-uuid clinician) error = %v; want nil", err)
	}
	if appts == nil {
		t.Fatal("ListForClinician(non-uuid clinician) returned nil; want an empty slice")
	}
	if len(appts) != 0 {
		t.Fatalf("ListForClinician(non-uuid clinician) returned %d appointments; want 0", len(appts))
	}

	if pool.called {
		t.Fatal("ListForClinician(non-uuid) called the pool")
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

	appt := synthAppointment(
		"11111111-1111-4111-8111-111111111111",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"33333333-3333-4333-8333-333333333333",
		"eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
	)
	err = store.Create(context.Background(), appt)
	if err == nil {
		t.Fatal("Create returned nil for a failing transaction")
	}
	if err.Error() != "schedpg: insert appointment (SQLSTATE 23514)" {
		t.Fatalf("Create error = %q; want the fixed message with SQLSTATE 23514", err.Error())
	}
	if strings.Contains(err.Error(), detail) {
		t.Fatal("Create error carries the PostgreSQL Detail row")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		t.Fatal("Create error chain still reaches *pgconn.PgError")
	}
}

var _ tenancy.Pool = (*failPool)(nil)
