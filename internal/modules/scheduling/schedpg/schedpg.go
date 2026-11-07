// Package schedpg implements schedsvc.Store on PostgreSQL over the Scheduling
// module's appointments table.
//
// Every operation runs inside tenancy.WithTenant, so row level security scopes
// the transaction to the tenant; no value is formatted into SQL and every value
// is bound as a parameter. A missing appointment is not an error: it reports not
// found. A tenant, appointment, clinician, type, room or series id that is not a
// canonical uuid is refused before the database. Empty room and series ids are
// stored as NULL and read back as the empty string. Times are read back in UTC.
//
// Create accepts only synthetic appointments that pass scheduling.Validate and
// inserts one row. Update changes only the mutable appointment columns and
// reports ErrNotFound when no row was updated. Neither method deletes.
package schedpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("schedpg: missing pool")

// ErrInvalid is returned for an appointment that fails validation, including an
// id that is not a canonical uuid.
var ErrInvalid = errors.New("schedpg: invalid appointment")

// ErrNotFound is returned by Update when no appointment row was updated.
var ErrNotFound = errors.New("schedpg: appointment not found")

// Store is a schedsvc.Store backed by the Scheduling module's appointments table.
type Store struct {
	pool tenancy.Pool
}

var _ schedsvc.Store = (*Store)(nil)

// New returns a Store over pool. It refuses a nil pool before any use.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// schedpgDBError is a fixed operation message plus, when there was one, the
// PostgreSQL SQLSTATE code. It holds no original error, so a PgError's Detail
// field can never ride along. It is not a wrapper: errors.As cannot find a
// *pgconn.PgError in it.
type schedpgDBError struct {
	operation string
	code      string
}

func (e schedpgDBError) Error() string {
	if e.code == "" {
		return "schedpg: " + e.operation
	}
	return fmt.Sprintf("schedpg: %s (SQLSTATE %s)", e.operation, e.code)
}

// dbError turns a database error into a fixed message carrying the SQLSTATE code
// when the error is a *pgconn.PgError. It never wraps the original error.
func dbError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return schedpgDBError{operation: operation, code: pgErr.Code}
	}
	return schedpgDBError{operation: operation}
}

// finalError keeps an already fixed database error, keeps tenancy's invalid
// tenant error, and turns any other PostgreSQL error into a fixed message with
// its SQLSTATE code.
func finalError(operation string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) {
		return err
	}
	if _, ok := err.(schedpgDBError); ok {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return schedpgDBError{operation: operation, code: pgErr.Code}
	}
	return err
}

const (
	appointmentSelectSQL = `SELECT id::text, tenant_id::text, clinician_id::text,
		client_ref::text, type_id::text, room_id::text, series_id::text,
		starts_at, ends_at, status, synthetic, created_at, updated_at
		FROM appointments
		WHERE id = $1 AND tenant_id = $2`

	listAllSQL = `SELECT id::text, tenant_id::text, clinician_id::text,
		client_ref::text, type_id::text, room_id::text, series_id::text,
		starts_at, ends_at, status, synthetic, created_at, updated_at
		FROM appointments
		WHERE tenant_id = $1 AND ends_at > $2 AND starts_at < $3
		ORDER BY starts_at, id`

	listClinicianSQL = `SELECT id::text, tenant_id::text, clinician_id::text,
		client_ref::text, type_id::text, room_id::text, series_id::text,
		starts_at, ends_at, status, synthetic, created_at, updated_at
		FROM appointments
		WHERE tenant_id = $1 AND clinician_id = $2 AND ends_at > $3 AND starts_at < $4
		ORDER BY starts_at, id`

	insertSQL = `INSERT INTO appointments
		(id, tenant_id, clinician_id, client_ref, type_id, room_id, series_id,
		 starts_at, ends_at, status, synthetic, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	updateSQL = `UPDATE appointments
		SET clinician_id = $3, client_ref = $4, type_id = $5, room_id = $6,
			series_id = $7, starts_at = $8, ends_at = $9, status = $10,
			updated_at = $11
		WHERE id = $1 AND tenant_id = $2`
)

// rowScanner is implemented by both pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanAppointment reads one appointment row and returns it with UTC times and
// empty text for NULL room and series ids.
func scanAppointment(row rowScanner) (scheduling.Appointment, error) {
	var (
		idText        string
		tenantText    string
		clinicianText string
		clientRefText string
		typeText      string
		room          *string
		series        *string
		start         time.Time
		end           time.Time
		status        string
		synthetic     bool
		createdAt     time.Time
		updatedAt     time.Time
	)
	if err := row.Scan(
		&idText, &tenantText, &clinicianText, &clientRefText, &typeText,
		&room, &series, &start, &end, &status, &synthetic, &createdAt, &updatedAt,
	); err != nil {
		return scheduling.Appointment{}, err
	}
	return scheduling.Appointment{
		ID:          idText,
		TenantID:    tenantText,
		ClinicianID: clinicianText,
		ClientRef:   clientRefText,
		TypeID:      typeText,
		RoomID:      textFromNull(room),
		SeriesID:    textFromNull(series),
		Start:       start.UTC(),
		End:         end.UTC(),
		Status:      scheduling.Status(status),
		Synthetic:   synthetic,
		CreatedAt:   createdAt.UTC(),
		UpdatedAt:   updatedAt.UTC(),
	}, nil
}

// validateAppointment refuses a non-synthetic appointment or one that fails
// scheduling.Validate. A validation failure is reported as ErrInvalid.
func validateAppointment(appt scheduling.Appointment) error {
	if !appt.Synthetic {
		return schedsvc.ErrNotSynthetic
	}
	if err := appt.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// Get implements schedsvc.Store. A tenantID or apptID that is not a canonical
// uuid returns not found without touching the database. pgx.ErrNoRows for the
// row is not found, not an error.
func (s *Store) Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error) {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return scheduling.Appointment{}, false, nil
	}
	id, ok := uuidBytes(apptID)
	if !ok {
		return scheduling.Appointment{}, false, nil
	}

	var appt scheduling.Appointment
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		got, err := scanAppointment(tx.QueryRow(ctx, appointmentSelectSQL, id, tenant))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return dbError("read appointment", err)
		}
		appt = got
		found = true
		return nil
	})
	if err != nil {
		return scheduling.Appointment{}, false, finalError("read appointment", err)
	}
	return appt, found, nil
}

// ListForClinician implements schedsvc.Store. It returns appointments in the
// tenant that overlap [from, to), for clinicianID or for every clinician when
// clinicianID is empty, ordered by starts_at then id. A tenantID or non-empty
// clinicianID that is not a canonical uuid returns an empty list without
// touching the database. An empty slice, not nil, is returned for no matches.
func (s *Store) ListForClinician(ctx context.Context, tenantID, clinicianID string, from, to time.Time) ([]scheduling.Appointment, error) {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return []scheduling.Appointment{}, nil
	}
	if clinicianID == "" {
		appts := make([]scheduling.Appointment, 0)
		err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, listAllSQL, tenant, from.UTC(), to.UTC())
			if err != nil {
				return dbError("list appointments for clinician", err)
			}
			defer rows.Close()
			for rows.Next() {
				appt, err := scanAppointment(rows)
				if err != nil {
					return dbError("read appointment", err)
				}
				appts = append(appts, appt)
			}
			if err := rows.Err(); err != nil {
				return dbError("read appointment", err)
			}
			return nil
		})
		if err != nil {
			return nil, finalError("list appointments for clinician", err)
		}
		return appts, nil
	}

	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return []scheduling.Appointment{}, nil
	}

	appts := make([]scheduling.Appointment, 0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listClinicianSQL, tenant, clinician, from.UTC(), to.UTC())
		if err != nil {
			return dbError("list appointments for clinician", err)
		}
		defer rows.Close()
		for rows.Next() {
			appt, err := scanAppointment(rows)
			if err != nil {
				return dbError("read appointment", err)
			}
			appts = append(appts, appt)
		}
		if err := rows.Err(); err != nil {
			return dbError("read appointment", err)
		}
		return nil
	})
	if err != nil {
		return nil, finalError("list appointments for clinician", err)
	}
	return appts, nil
}

// Create implements schedsvc.Store. It refuses a non-synthetic appointment or
// one that fails validation before touching the database, then inserts one row
// inside the appointment's tenant transaction. Empty room and series ids are
// stored as NULL.
func (s *Store) Create(ctx context.Context, appt scheduling.Appointment) error {
	if err := validateAppointment(appt); err != nil {
		return err
	}

	id, ok := uuidBytes(appt.ID)
	if !ok {
		return ErrInvalid
	}
	tenant, ok := uuidBytes(appt.TenantID)
	if !ok {
		return ErrInvalid
	}
	clinician, ok := uuidBytes(appt.ClinicianID)
	if !ok {
		return ErrInvalid
	}
	clientRef, ok := uuidBytes(appt.ClientRef)
	if !ok {
		return ErrInvalid
	}
	typeID, ok := uuidBytes(appt.TypeID)
	if !ok {
		return ErrInvalid
	}
	var roomArg any
	if appt.RoomID != "" {
		room, ok := uuidBytes(appt.RoomID)
		if !ok {
			return ErrInvalid
		}
		roomArg = room
	}
	var seriesArg any
	if appt.SeriesID != "" {
		series, ok := uuidBytes(appt.SeriesID)
		if !ok {
			return ErrInvalid
		}
		seriesArg = series
	}

	err := tenancy.WithTenant(ctx, s.pool, appt.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertSQL,
			id, tenant, clinician, clientRef, typeID, roomArg, seriesArg,
			appt.Start.UTC(), appt.End.UTC(), string(appt.Status),
			appt.Synthetic, appt.CreatedAt.UTC(), appt.UpdatedAt.UTC(),
		)
		if err != nil {
			return dbError("insert appointment", err)
		}
		return nil
	})
	if err != nil {
		return finalError("insert appointment", err)
	}
	return nil
}

// Update implements schedsvc.Store. It refuses a non-synthetic appointment or
// one that fails validation before touching the database, then updates the
// clinician, client reference, type, room, series, start, end, status and
// updated_at for the row with that id and tenant. Zero rows updated returns
// ErrNotFound. It never deletes.
func (s *Store) Update(ctx context.Context, appt scheduling.Appointment) error {
	if err := validateAppointment(appt); err != nil {
		return err
	}

	id, ok := uuidBytes(appt.ID)
	if !ok {
		return ErrInvalid
	}
	tenant, ok := uuidBytes(appt.TenantID)
	if !ok {
		return ErrInvalid
	}
	clinician, ok := uuidBytes(appt.ClinicianID)
	if !ok {
		return ErrInvalid
	}
	clientRef, ok := uuidBytes(appt.ClientRef)
	if !ok {
		return ErrInvalid
	}
	typeID, ok := uuidBytes(appt.TypeID)
	if !ok {
		return ErrInvalid
	}
	var roomArg any
	if appt.RoomID != "" {
		room, ok := uuidBytes(appt.RoomID)
		if !ok {
			return ErrInvalid
		}
		roomArg = room
	}
	var seriesArg any
	if appt.SeriesID != "" {
		series, ok := uuidBytes(appt.SeriesID)
		if !ok {
			return ErrInvalid
		}
		seriesArg = series
	}

	updated := false
	err := tenancy.WithTenant(ctx, s.pool, appt.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateSQL,
			id, tenant, clinician, clientRef, typeID, roomArg, seriesArg,
			appt.Start.UTC(), appt.End.UTC(), string(appt.Status), appt.UpdatedAt.UTC(),
		)
		if err != nil {
			return dbError("update appointment", err)
		}
		if tag.RowsAffected() > 0 {
			updated = true
		}
		return nil
	})
	if err != nil {
		return finalError("update appointment", err)
	}
	if !updated {
		return ErrNotFound
	}
	return nil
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

// textFromNull reads a NULL text value back as the empty string.
func textFromNull(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
