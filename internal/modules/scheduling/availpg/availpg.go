// Package availpg implements PostgreSQL reads and synthetic seeding writes for
// a clinician's opening hours over the Scheduling module's availability_rules
// and availability_exceptions tables.
//
// Every method runs inside tenancy.WithTenant, so row level security scopes the
// transaction to the tenant it is given; every value is bound as a parameter.
// Reads return nil for a tenant or clinician id that is not a canonical uuid,
// and writes return ErrInvalid before touching the database. Any other database
// failure is returned wrapped in a fixed message that carries no row value.
//
// AddRule and AddException are seeding writes only: they refuse invalid clock
// times, weekdays and kinds before the database, write each row with
// synthetic = true, and never delete anything.
package availpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("availpg: missing pool")

// ErrInvalid is returned by the seeding writes for an input that cannot be
// written: a non-canonical tenant or clinician id, a bad clock time, a weekday
// outside 0-6, or an exception kind that is neither off nor extra.
var ErrInvalid = errors.New("availpg: invalid availability input")

// Store reads a clinician's opening hours from the Scheduling module's tables
// and seeds synthetic rules and exceptions into them.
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

// availpgDBError is a fixed operation message plus, when there was one, the
// PostgreSQL SQLSTATE code. It holds no original error, so a PgError's Detail
// field can never ride along. It is not a wrapper: errors.As cannot find a
// *pgconn.PgError in it.
type availpgDBError struct {
	operation string
	code      string
}

func (e availpgDBError) Error() string {
	if e.code == "" {
		return "availpg: " + e.operation
	}
	return fmt.Sprintf("availpg: %s (SQLSTATE %s)", e.operation, e.code)
}

// dbError turns a database error into a fixed message carrying the SQLSTATE
// code when the error is a *pgconn.PgError. It never wraps the original error.
func dbError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return availpgDBError{operation: operation, code: pgErr.Code}
	}
	return availpgDBError{operation: operation}
}

// finalError keeps a validation error or an already fixed database error, and
// turns any other database error into a fixed message with its SQLSTATE code.
func finalError(operation string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) {
		return err
	}
	if _, ok := err.(availpgDBError); ok {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return availpgDBError{operation: operation, code: pgErr.Code}
	}
	return err
}

const rulesSelectSQL = `SELECT weekday, start_time, end_time
	FROM availability_rules
	WHERE clinician_id = $1
	  AND retired_at IS NULL
	ORDER BY weekday, start_time`

const exceptionsSelectSQL = `SELECT starts_at, ends_at, kind
	FROM availability_exceptions
	WHERE clinician_id = $1
	  AND cancelled_at IS NULL
	  AND ends_at > $2
	  AND starts_at < $3
	ORDER BY starts_at, id`

const insertRuleSQL = `INSERT INTO availability_rules
	(tenant_id, clinician_id, weekday, start_time, end_time, synthetic)
	VALUES ($1, $2, $3, $4, $5, true)`

const insertExceptionSQL = `INSERT INTO availability_exceptions
	(tenant_id, clinician_id, starts_at, ends_at, kind, synthetic)
	VALUES ($1, $2, $3, $4, $5, true)`

// Rules returns the clinician's non-retired weekly rules in tenantID, ordered by
// weekday then start_time. Weekday comes from the weekday column as a
// time.Weekday, where 0 is Sunday, and Start and End are "HH:MM". A tenant or
// clinician id that is not a canonical uuid returns nil without touching the
// database.
func (s *Store) Rules(ctx context.Context, tenantID, clinicianID string) ([]availability.WeeklyRule, error) {
	if _, ok := uuidBytes(tenantID); !ok {
		return nil, nil
	}
	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return nil, nil
	}

	rules := make([]availability.WeeklyRule, 0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, rulesSelectSQL, clinician)
		if err != nil {
			return dbError("read availability rules", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				weekday int
				start   time.Time
				end     time.Time
			)
			if err := rows.Scan(&weekday, &start, &end); err != nil {
				return dbError("read availability rule", err)
			}
			rules = append(rules, availability.WeeklyRule{
				Weekday: time.Weekday(weekday),
				Start:   start.Format("15:04"),
				End:     end.Format("15:04"),
			})
		}
		if err := rows.Err(); err != nil {
			return dbError("read availability rules", err)
		}
		return nil
	})
	if err != nil {
		return nil, finalError("read availability rules", err)
	}
	return rules, nil
}

// Exceptions returns the clinician's non-cancelled exceptions in tenantID that
// overlap [from, to), ordered by starts_at then id. An exception overlaps when
// ends_at > from and starts_at < to, so an exception that only touches from or
// to is excluded. "off" maps to availability.Off, "extra" to availability.Extra,
// and every returned time is in UTC. A tenant or clinician id that is not a
// canonical uuid returns nil without touching the database.
func (s *Store) Exceptions(ctx context.Context, tenantID, clinicianID string, from, to time.Time) ([]availability.Exception, error) {
	if _, ok := uuidBytes(tenantID); !ok {
		return nil, nil
	}
	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return nil, nil
	}

	exceptions := make([]availability.Exception, 0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, exceptionsSelectSQL, clinician, from.UTC(), to.UTC())
		if err != nil {
			return dbError("read availability exceptions", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				start time.Time
				end   time.Time
				kind  string
			)
			if err := rows.Scan(&start, &end, &kind); err != nil {
				return dbError("read availability exception", err)
			}
			var exceptionKind availability.ExceptionKind
			switch kind {
			case "off":
				exceptionKind = availability.Off
			case "extra":
				exceptionKind = availability.Extra
			default:
				return dbError("read availability exception", errors.New("unrecognized exception kind"))
			}
			exceptions = append(exceptions, availability.Exception{
				Start: start.UTC(),
				End:   end.UTC(),
				Kind:  exceptionKind,
			})
		}
		if err := rows.Err(); err != nil {
			return dbError("read availability exceptions", err)
		}
		return nil
	})
	if err != nil {
		return nil, finalError("read availability exceptions", err)
	}
	return exceptions, nil
}

// AddRule writes one synthetic weekly rule for the clinician in tenantID. It
// refuses a rule whose Start or End is not a valid "HH:MM" clock time, whose End
// is not after its Start, or whose weekday is outside 0-6, before touching the
// database. A tenant or clinician id that is not a canonical uuid is refused
// with ErrInvalid. The row carries synthetic = true. Nothing is deleted.
func (s *Store) AddRule(ctx context.Context, tenantID, clinicianID string, r availability.WeeklyRule) error {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return ErrInvalid
	}
	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return ErrInvalid
	}
	if err := validateRule(r); err != nil {
		return ErrInvalid
	}

	start, _ := clockTime(r.Start)
	end, _ := clockTime(r.End)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertRuleSQL,
			tenant, clinician, int(r.Weekday), start, end,
		); err != nil {
			return dbError("insert availability rule", err)
		}
		return nil
	})
	if err != nil {
		return finalError("insert availability rule", err)
	}
	return nil
}

// AddException writes one synthetic dated exception for the clinician in
// tenantID. It refuses an exception whose End is not after its Start or whose
// Kind is neither Off nor Extra, before touching the database. A tenant or
// clinician id that is not a canonical uuid is refused with ErrInvalid. The row
// carries synthetic = true. Nothing is deleted.
func (s *Store) AddException(ctx context.Context, tenantID, clinicianID string, e availability.Exception) error {
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return ErrInvalid
	}
	clinician, ok := uuidBytes(clinicianID)
	if !ok {
		return ErrInvalid
	}
	if err := validateException(e); err != nil {
		return ErrInvalid
	}

	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertExceptionSQL,
			tenant, clinician, e.Start.UTC(), e.End.UTC(), e.Kind.String(),
		); err != nil {
			return dbError("insert availability exception", err)
		}
		return nil
	})
	if err != nil {
		return finalError("insert availability exception", err)
	}
	return nil
}

// validateRule refuses a rule that cannot be written: a bad "HH:MM" start or
// end, an end that is not after its start, or a weekday outside 0-6.
func validateRule(r availability.WeeklyRule) error {
	if r.Weekday < 0 || r.Weekday > 6 {
		return ErrInvalid
	}
	start, err := clockTime(r.Start)
	if err != nil {
		return err
	}
	end, err := clockTime(r.End)
	if err != nil {
		return err
	}
	if !end.After(start) {
		return ErrInvalid
	}
	return nil
}

// validateException refuses an exception that cannot be written: an end that is
// not after its start, or a kind that is neither Off nor Extra.
func validateException(e availability.Exception) error {
	if e.Kind != availability.Off && e.Kind != availability.Extra {
		return ErrInvalid
	}
	if !e.End.After(e.Start) {
		return ErrInvalid
	}
	return nil
}

// clockTime reads a strict "HH:MM" 24-hour clock time and returns that time of
// day. Unpadded, signed, spaced or out-of-range parts, and any other shape, are
// errors.
func clockTime(text string) (time.Time, error) {
	if len(text) != 5 || text[2] != ':' ||
		!digit(text, 0) || !digit(text, 1) || !digit(text, 3) || !digit(text, 4) {
		return time.Time{}, ErrInvalid
	}
	hour := int(text[0]-'0')*10 + int(text[1]-'0')
	minute := int(text[3]-'0')*10 + int(text[4]-'0')
	if hour > 23 || minute > 59 {
		return time.Time{}, ErrInvalid
	}
	return time.Date(2000, time.January, 1, hour, minute, 0, 0, time.UTC), nil
}

func digit(s string, i int) bool {
	return s[i] >= '0' && s[i] <= '9'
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
