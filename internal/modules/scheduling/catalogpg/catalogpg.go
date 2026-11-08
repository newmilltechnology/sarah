// Package catalogpg implements PostgreSQL reads and synthetic seeding writes
// for a clinician's schedule time zone and a tenant's appointment types, over
// the Scheduling module's schedules and appointment_types tables.
//
// Every method runs inside tenancy.WithTenant, so row level security scopes the
// transaction to the tenant it is given; every value is bound as a parameter.
// ScheduleFor reports not found for a tenant or clinician id that is not a
// canonical uuid, and AppointmentTypes returns nil for a tenant id that is not
// a canonical uuid, both without touching the database. The seeding writes
// refuse the same ids before the database, with ErrInvalid, along with a time
// zone that is empty or that time.LoadLocation rejects, an empty appointment
// type name, and a length that is not a whole number of minutes between 1 and
// 480. Any other database failure is returned as a fixed message that carries
// the SQLSTATE code and no row value.
//
// PutSchedule and AddAppointmentType are seeding writes only: every row they
// write carries synthetic = true, and nothing is ever deleted. PutSchedule
// inserts the clinician's schedule, or updates time_zone when the tenant and
// clinician already have one. A duplicate appointment type name in the tenant
// is reported as ErrDuplicate, detected by SQLSTATE 23505.
package catalogpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("catalogpg: missing pool")

// ErrInvalid is returned by the seeding writes for an input that cannot be
// written: a non-canonical tenant, clinician, schedule or type id, an empty
// time zone, a time zone that time.LoadLocation rejects, an empty appointment
// type name, or a length that is not a whole number of minutes between 1 and
// 480.
var ErrInvalid = errors.New("catalogpg: invalid catalog input")

// ErrDuplicate is returned by AddAppointmentType when the tenant already has
// an appointment type with that name, detected by SQLSTATE 23505.
var ErrDuplicate = errors.New("catalogpg: duplicate appointment type name")

// Store reads a clinician's schedule and a tenant's appointment types from the
// Scheduling module's tables and seeds synthetic rows into them.
type Store struct {
	pool tenancy.Pool
}

// New returns a Store over pool. It refuses a nil pool before any use.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// catalogpgDBError is a fixed operation message plus, when there was one, the
// PostgreSQL SQLSTATE code. It holds no original error, so a PgError's Detail
// field can never ride along. It is not a wrapper: errors.As cannot find a
// *pgconn.PgError in it.
type catalogpgDBError struct {
	operation string
	code      string
}

func (e catalogpgDBError) Error() string {
	if e.code == "" {
		return "catalogpg: " + e.operation
	}
	return fmt.Sprintf("catalogpg: %s (SQLSTATE %s)", e.operation, e.code)
}

// dbError turns a database error into a fixed message carrying the SQLSTATE
// code when the error is a *pgconn.PgError. It never wraps the original error.
func dbError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return catalogpgDBError{operation: operation, code: pgErr.Code}
	}
	return catalogpgDBError{operation: operation}
}

// finalError keeps tenancy's invalid tenant error, keeps a duplicate-name
// error and an already fixed database error, and turns any other PostgreSQL
// error into a fixed message with its SQLSTATE code.
func finalError(operation string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) || errors.Is(err, ErrDuplicate) {
		return err
	}
	if _, ok := err.(catalogpgDBError); ok {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return catalogpgDBError{operation: operation, code: pgErr.Code}
	}
	return err
}

const (
	scheduleSelectSQL = `SELECT id::text, tenant_id::text, clinician_id::text, time_zone
		FROM schedules
		WHERE tenant_id = $1 AND clinician_id = $2`

	putScheduleSQL = `INSERT INTO schedules
		(tenant_id, clinician_id, time_zone, synthetic)
		VALUES ($1, $2, $3, true)
		ON CONFLICT (tenant_id, clinician_id) DO UPDATE SET time_zone = EXCLUDED.time_zone`

	putScheduleWithIDSQL = `INSERT INTO schedules
		(id, tenant_id, clinician_id, time_zone, synthetic)
		VALUES ($1, $2, $3, $4, true)
		ON CONFLICT (tenant_id, clinician_id) DO UPDATE SET time_zone = EXCLUDED.time_zone`

	appointmentTypesSelectSQL = `SELECT id::text, tenant_id::text, name, length_minutes
		FROM appointment_types
		WHERE tenant_id = $1 AND retired_at IS NULL
		ORDER BY name, id`

	insertAppointmentTypeSQL = `INSERT INTO appointment_types
		(tenant_id, name, length_minutes, synthetic)
		VALUES ($1, $2, $3, true)`

	insertAppointmentTypeWithIDSQL = `INSERT INTO appointment_types
		(id, tenant_id, name, length_minutes, synthetic)
		VALUES ($1, $2, $3, $4, true)`
)

// ScheduleFor returns the clinician's schedule in tenantID, found false when
// the tenant has no schedule for that clinician. A tenant or clinician id that
// is not a canonical uuid reports not found without touching the database.
func (s *Store) ScheduleFor(ctx context.Context, tenantID, clinicianID string) (scheduling.Schedule, bool, error) {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return scheduling.Schedule{}, false, nil
	}
	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return scheduling.Schedule{}, false, nil
	}

	var sched scheduling.Schedule
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			idText        string
			tenantText    string
			clinicianText string
			timeZone      string
		)
		err := tx.QueryRow(ctx, scheduleSelectSQL, tenant, clinician).
			Scan(&idText, &tenantText, &clinicianText, &timeZone)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return dbError("read schedule", err)
		}
		sched = scheduling.Schedule{
			ID:          idText,
			TenantID:    tenantText,
			ClinicianID: clinicianText,
			TimeZone:    timeZone,
		}
		found = true
		return nil
	})
	if err != nil {
		return scheduling.Schedule{}, false, finalError("read schedule", err)
	}
	return sched, found, nil
}

// PutSchedule is a synthetic seeding write. It refuses a tenant, clinician or
// schedule id that is not a canonical uuid, and a time zone that is empty or
// that time.LoadLocation rejects, before touching the database. It inserts the
// clinician's schedule with synthetic = true, or updates time_zone when the
// tenant and clinician already have one. An empty schedule id is generated by
// the database. Nothing is deleted.
func (s *Store) PutSchedule(ctx context.Context, sched scheduling.Schedule) error {
	tenant, ok := uuidBytes(sched.TenantID)
	if !ok {
		return ErrInvalid
	}
	clinician, ok := uuidBytes(sched.ClinicianID)
	if !ok {
		return ErrInvalid
	}
	var id [16]byte
	hasID := false
	if sched.ID != "" {
		id, ok = uuidBytes(sched.ID)
		if !ok {
			return ErrInvalid
		}
		hasID = true
	}
	if sched.TimeZone == "" {
		return ErrInvalid
	}
	if _, err := time.LoadLocation(sched.TimeZone); err != nil {
		return ErrInvalid
	}

	err := tenancy.WithTenant(ctx, s.pool, sched.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if hasID {
			_, err = tx.Exec(ctx, putScheduleWithIDSQL, id, tenant, clinician, sched.TimeZone)
		} else {
			_, err = tx.Exec(ctx, putScheduleSQL, tenant, clinician, sched.TimeZone)
		}
		if err != nil {
			return dbError("write schedule", err)
		}
		return nil
	})
	if err != nil {
		return finalError("write schedule", err)
	}
	return nil
}

// AppointmentTypes returns the tenant's appointment types with retired_at
// NULL, ordered by name then id, with Length read from length_minutes. A
// tenant id that is not a canonical uuid returns nil without touching the
// database. An empty slice, not nil, is returned for a tenant with no types.
func (s *Store) AppointmentTypes(ctx context.Context, tenantID string) ([]scheduling.AppointmentType, error) {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return nil, nil
	}

	types := make([]scheduling.AppointmentType, 0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, appointmentTypesSelectSQL, tenant)
		if err != nil {
			return dbError("read appointment types", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				idText        string
				tenantText    string
				name          string
				lengthMinutes int
			)
			if err := rows.Scan(&idText, &tenantText, &name, &lengthMinutes); err != nil {
				return dbError("read appointment type", err)
			}
			types = append(types, scheduling.AppointmentType{
				ID:       idText,
				TenantID: tenantText,
				Name:     name,
				Length:   time.Duration(lengthMinutes) * time.Minute,
			})
		}
		if err := rows.Err(); err != nil {
			return dbError("read appointment types", err)
		}
		return nil
	})
	if err != nil {
		return nil, finalError("read appointment types", err)
	}
	return types, nil
}

// AddAppointmentType is a synthetic seeding write. It refuses a tenant or type
// id that is not a canonical uuid, an empty Name, and a Length that is not a
// whole number of minutes between 1 and 480, before touching the database. It
// inserts the row with synthetic = true. An empty type id is generated by the
// database. A name the tenant already has returns ErrDuplicate, detected by
// SQLSTATE 23505. Nothing is deleted.
func (s *Store) AddAppointmentType(ctx context.Context, typ scheduling.AppointmentType) error {
	tenant, ok := uuidBytes(typ.TenantID)
	if !ok {
		return ErrInvalid
	}
	var id [16]byte
	hasID := false
	if typ.ID != "" {
		id, ok = uuidBytes(typ.ID)
		if !ok {
			return ErrInvalid
		}
		hasID = true
	}
	if typ.Name == "" {
		return ErrInvalid
	}
	minutes, ok := wholeMinutes(typ.Length)
	if !ok {
		return ErrInvalid
	}

	err := tenancy.WithTenant(ctx, s.pool, typ.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if hasID {
			_, err = tx.Exec(ctx, insertAppointmentTypeWithIDSQL, id, tenant, typ.Name, minutes)
		} else {
			_, err = tx.Exec(ctx, insertAppointmentTypeSQL, tenant, typ.Name, minutes)
		}
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrDuplicate
			}
			return dbError("insert appointment type", err)
		}
		return nil
	})
	if err != nil {
		return finalError("insert appointment type", err)
	}
	return nil
}

// wholeMinutes reports the number of minutes in d when d is a whole number of
// minutes between 1 and 480, and reports false for every other duration.
func wholeMinutes(d time.Duration) (int64, bool) {
	if d%time.Minute != 0 {
		return 0, false
	}
	minutes := int64(d / time.Minute)
	if minutes < 1 || minutes > 480 {
		return 0, false
	}
	return minutes, true
}

// uuidBytes parses a uuid string in the canonical 8-4-4-4-12 form, either case,
// into its 16 bytes. Any other spelling is refused.
func uuidBytes(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 36 {
		return b, false
	}
	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return [16]byte{}, false
			}
			continue
		}
		v, ok := hexDigit(s[i])
		if !ok {
			return [16]byte{}, false
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	if digits != 32 {
		return [16]byte{}, false
	}
	return b, true
}

// hexDigit returns the value of a hexadecimal digit, either case.
func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
