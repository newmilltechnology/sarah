package catalogpg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling"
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
	return nil, errors.New("catalogpg test: pool must not be called")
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
	testTenantA    = "11111111-1111-4111-8111-111111111111"
	testClinicianA = "33333333-3333-4333-8333-333333333333"
	testScheduleID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	testTypeID     = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
)

func synthSchedule() scheduling.Schedule {
	return scheduling.Schedule{
		TenantID:    testTenantA,
		ClinicianID: testClinicianA,
		TimeZone:    "America/New_York",
	}
}

func synthAppointmentType() scheduling.AppointmentType {
	return scheduling.AppointmentType{
		TenantID: testTenantA,
		Name:     "SYNTH-catalogpg-visit",
		Length:   30 * time.Minute,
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

func TestPutScheduleRefusesInvalidWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(s *scheduling.Schedule)
	}{
		{"non-uuid tenant", func(s *scheduling.Schedule) { s.TenantID = "not-a-uuid" }},
		{"non-uuid clinician", func(s *scheduling.Schedule) { s.ClinicianID = "not-a-uuid" }},
		{"non-uuid schedule id", func(s *scheduling.Schedule) { s.ID = "not-a-uuid" }},
		{"short schedule id", func(s *scheduling.Schedule) {
			s.ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa"
		}},
		{"empty time zone", func(s *scheduling.Schedule) { s.TimeZone = "" }},
		{"time zone LoadLocation rejects", func(s *scheduling.Schedule) { s.TimeZone = "Mars/Olympus_Mons" }},
	}
	for _, tc := range cases {
		sched := synthSchedule()
		tc.mutate(&sched)
		if err := store.PutSchedule(context.Background(), sched); !errors.Is(err, ErrInvalid) {
			t.Errorf("PutSchedule(%s) error = %v; want ErrInvalid", tc.name, err)
		}
	}
	if pool.called {
		t.Fatal("PutSchedule(invalid) called the pool")
	}
}

func TestAddAppointmentTypeRefusesInvalidWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(t *scheduling.AppointmentType)
	}{
		{"non-uuid tenant", func(a *scheduling.AppointmentType) { a.TenantID = "not-a-uuid" }},
		{"non-uuid type id", func(a *scheduling.AppointmentType) { a.ID = "not-a-uuid" }},
		{"empty name", func(a *scheduling.AppointmentType) { a.Name = "" }},
		{"zero length", func(a *scheduling.AppointmentType) { a.Length = 0 }},
		{"seconds length", func(a *scheduling.AppointmentType) { a.Length = 90 * time.Second }},
		{"fractional minutes", func(a *scheduling.AppointmentType) { a.Length = 30*time.Minute + 30*time.Second }},
		{"length below one minute", func(a *scheduling.AppointmentType) { a.Length = time.Minute - time.Nanosecond }},
		{"negative length", func(a *scheduling.AppointmentType) { a.Length = -30 * time.Minute }},
		{"length above 480 minutes", func(a *scheduling.AppointmentType) { a.Length = 481 * time.Minute }},
	}
	for _, tc := range cases {
		typ := synthAppointmentType()
		tc.mutate(&typ)
		if err := store.AddAppointmentType(context.Background(), typ); !errors.Is(err, ErrInvalid) {
			t.Errorf("AddAppointmentType(%s) error = %v; want ErrInvalid", tc.name, err)
		}
	}
	if pool.called {
		t.Fatal("AddAppointmentType(invalid) called the pool")
	}
}

func TestScheduleForRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, clinicianID := range []string{"not-a-uuid", "33333333-3333-4333-8333-33333333333"} {
		sched, found, err := store.ScheduleFor(context.Background(), testTenantA, clinicianID)
		if err != nil {
			t.Fatalf("ScheduleFor(clinician %q) error = %v; want nil", clinicianID, err)
		}
		if found {
			t.Fatalf("ScheduleFor(clinician %q) reported found", clinicianID)
		}
		if sched.ID != "" || sched.TenantID != "" || sched.ClinicianID != "" || sched.TimeZone != "" {
			t.Fatalf("ScheduleFor(clinician %q) returned a non-zero schedule", clinicianID)
		}
	}

	sched, found, err := store.ScheduleFor(context.Background(), "not-a-uuid", testClinicianA)
	if err != nil {
		t.Fatalf("ScheduleFor(non-uuid tenant) error = %v; want nil", err)
	}
	if found {
		t.Fatal("ScheduleFor(non-uuid tenant) reported found")
	}
	if sched.ID != "" || sched.TenantID != "" || sched.ClinicianID != "" || sched.TimeZone != "" {
		t.Fatal("ScheduleFor(non-uuid tenant) returned a non-zero schedule")
	}

	if pool.called {
		t.Fatal("ScheduleFor(non-uuid) called the pool")
	}
}

func TestAppointmentTypesRejectsNonUUIDWithoutPool(t *testing.T) {
	pool := &failPool{}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	types, err := store.AppointmentTypes(context.Background(), "not-a-uuid")
	if err != nil {
		t.Fatalf("AppointmentTypes(non-uuid tenant) error = %v; want nil", err)
	}
	if types != nil {
		t.Fatalf("AppointmentTypes(non-uuid tenant) returned %v; want nil", types)
	}

	if pool.called {
		t.Fatal("AppointmentTypes(non-uuid) called the pool")
	}
}

func TestAddAppointmentTypeDuplicateNameIsErrDuplicate(t *testing.T) {
	pool := &pgErrPool{tx: &fakeTx{err: &pgconn.PgError{
		Code:    "23505",
		Detail:  "SYNTH-failing-row-detail",
		Message: `duplicate key value violates unique constraint "appointment_types_tenant_id_name_key"`,
	}}}
	store, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	typ := synthAppointmentType()
	typ.ID = testTypeID
	err = store.AddAppointmentType(context.Background(), typ)
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("AddAppointmentType(duplicate) error = %v; want ErrDuplicate", err)
	}
	if strings.Contains(err.Error(), "SYNTH-failing-row-detail") {
		t.Fatalf("AddAppointmentType(duplicate) error %q carries the PostgreSQL Detail row", err.Error())
	}
	if !pool.called {
		t.Fatal("AddAppointmentType(duplicate) did not call the pool")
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

	sched := synthSchedule()
	sched.ID = testScheduleID
	err = store.PutSchedule(context.Background(), sched)
	if err == nil {
		t.Fatal("PutSchedule returned nil for a failing transaction")
	}
	if err.Error() != "catalogpg: write schedule (SQLSTATE 23514)" {
		t.Fatalf("PutSchedule error = %q; want the fixed message with SQLSTATE 23514", err.Error())
	}
	if strings.Contains(err.Error(), detail) {
		t.Fatal("PutSchedule error carries the PostgreSQL Detail row")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		t.Fatal("PutSchedule error chain still reaches *pgconn.PgError")
	}
}

var _ tenancy.Pool = (*failPool)(nil)
