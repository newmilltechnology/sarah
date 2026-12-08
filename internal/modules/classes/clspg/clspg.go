// Package clspg implements classes.Store on PostgreSQL, over the tables
// of migration 31001.
//
// A booking, a cancellation and a fill lock the session's row first, so
// two bookings at once never take the same last seat. Every method checks
// its ids before any query, runs inside tenancy.WithTenant for the
// business, filters by tenant_id as well as row level security, and
// passes values only as bind parameters. Every write saves its pending
// audit record (audit_outbox) in the same transaction. Nothing is
// deleted.
package clspg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	cls "newmill-platform/internal/modules/classes"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("clspg: id is not a uuid")

// Store is a classes.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ cls.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool, synthetic bool) (*Store, error) {
	if pool == nil {
		return nil, errors.New("clspg: pool is required")
	}
	return &Store{pool: pool, synthetic: synthetic}, nil
}

func uuids(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func optUUID(list ...string) error {
	for _, id := range list {
		if id != "" && !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, what string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if e.TenantID != tenantID {
		return errors.New("clspg: audit event is for another business")
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return err
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
	for _, known := range []error{cls.ErrConflict, cls.ErrNotFound} {
		if errors.Is(err, known) {
			return known
		}
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return cls.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("clspg: %s: %w", what, err)
	}
	return nil
}

func (s *Store) read(ctx context.Context, tenantID, what string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	err := tenancy.WithTenant(ctx, s.pool, tenantID, fn)
	if errors.Is(err, cls.ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("clspg: %s: %w", what, err)
	}
	return nil
}

func checkClass(c cls.Class) error {
	if err := uuids(append([]string{c.TenantID, c.ID}, c.StaffIDs...)...); err != nil {
		return err
	}
	return optUUID(c.LevelRef)
}

const classCols = `id::text, title, location, staff_ids::text[], capacity, per_staff, COALESCE(level_ref::text, ''), active, version,
	created_at, updated_at`

func scanClass(row pgx.Row, tenantID string) (cls.Class, error) {
	c := cls.Class{TenantID: tenantID}
	if err := row.Scan(&c.ID, &c.Title, &c.Location, &c.StaffIDs, &c.Capacity, &c.PerStaff, &c.LevelRef, &c.Active, &c.Version,
		&c.CreatedAt, &c.UpdatedAt); err != nil {
		return cls.Class{}, err
	}
	if c.StaffIDs == nil {
		c.StaffIDs = []string{}
	}
	c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
	return c, nil
}

func staff(c cls.Class) []string {
	if c.StaffIDs == nil {
		return []string{}
	}
	return c.StaffIDs
}

// InsertClass implements classes.Store.
func (s *Store) InsertClass(ctx context.Context, c cls.Class, e audit.Event) error {
	if err := checkClass(c); err != nil {
		return err
	}
	return s.write(ctx, c.TenantID, e, "insert class", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO classes_classes (id, tenant_id, title, location, staff_ids, capacity, per_staff, level_ref,
			active, version, created_at, updated_at, synthetic)
			VALUES ($1, $2, $3, $4, $5::text[]::uuid[], $6, $7, NULLIF($8::text, '')::uuid, $9, $10, $11, $12, $13)`,
			c.ID, c.TenantID, c.Title, c.Location, staff(c), c.Capacity, c.PerStaff, c.LevelRef, c.Active, c.Version, c.CreatedAt,
			c.UpdatedAt, s.synthetic)
		return err
	})
}

// UpdateClass implements classes.Store.
func (s *Store) UpdateClass(ctx context.Context, c cls.Class, e audit.Event) error {
	if err := checkClass(c); err != nil {
		return err
	}
	return s.write(ctx, c.TenantID, e, "update class", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE classes_classes SET title = $3, location = $4, staff_ids = $5::text[]::uuid[], capacity = $6,
			per_staff = $7, level_ref = NULLIF($8::text, '')::uuid, active = $9, version = $10, updated_at = $11
			WHERE tenant_id = $1 AND id = $2 AND version = $10 - 1`,
			c.TenantID, c.ID, c.Title, c.Location, staff(c), c.Capacity, c.PerStaff, c.LevelRef, c.Active, c.Version, c.UpdatedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return cls.ErrConflict
		}
		return nil
	})
}

// Class implements classes.Store.
func (s *Store) Class(ctx context.Context, tenantID, id string) (cls.Class, error) {
	if err := uuids(tenantID, id); err != nil {
		return cls.Class{}, err
	}
	var c cls.Class
	err := s.read(ctx, tenantID, "class", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanClass(tx.QueryRow(ctx, `SELECT `+classCols+` FROM classes_classes WHERE tenant_id = $1 AND id = $2`, tenantID, id),
			tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return cls.ErrNotFound
		}
		return err
	})
	return c, err
}

// Classes implements classes.Store.
func (s *Store) Classes(ctx context.Context, tenantID string) ([]cls.Class, error) {
	if err := uuids(tenantID); err != nil {
		return nil, err
	}
	out := []cls.Class{}
	err := s.read(ctx, tenantID, "classes", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+classCols+` FROM classes_classes WHERE tenant_id = $1 ORDER BY title, id`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanClass(rows, tenantID)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// InsertSessions implements classes.Store.
func (s *Store) InsertSessions(ctx context.Context, tenantID string, list []cls.Session, e audit.Event) error {
	if err := uuids(tenantID); err != nil {
		return err
	}
	for _, ss := range list {
		if ss.TenantID != tenantID {
			return ErrBadID
		}
		if err := uuids(ss.ID, ss.ClassID); err != nil {
			return err
		}
	}
	return s.write(ctx, tenantID, e, "insert sessions", func(ctx context.Context, tx pgx.Tx) error {
		for _, ss := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO classes_sessions (id, tenant_id, class_id, starts_at, minutes, status, version,
				synthetic) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
				ss.ID, ss.TenantID, ss.ClassID, ss.StartsAt, ss.Minutes, ss.Status, ss.Version, s.synthetic); err != nil {
				var pg *pgconn.PgError
				if errors.As(err, &pg) && pg.Code == "23503" {
					return cls.ErrNotFound
				}
				return err
			}
		}
		return nil
	})
}

// UpdateSession implements classes.Store.
func (s *Store) UpdateSession(ctx context.Context, ss cls.Session, e audit.Event) error {
	if err := uuids(ss.TenantID, ss.ID); err != nil {
		return err
	}
	return s.write(ctx, ss.TenantID, e, "update session", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE classes_sessions SET status = $3, version = $4
			WHERE tenant_id = $1 AND id = $2 AND version = $4 - 1`, ss.TenantID, ss.ID, ss.Status, ss.Version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return cls.ErrConflict
		}
		return nil
	})
}

const sessionCols = `ss.id::text, ss.class_id::text, ss.starts_at, ss.minutes, ss.status, ss.version,
	(SELECT count(*) FROM classes_seats st WHERE st.tenant_id = ss.tenant_id AND st.session_id = ss.id
		AND st.status IN ('booked', 'attended', 'no_show'))::integer,
	(SELECT count(*) FROM classes_seats st WHERE st.tenant_id = ss.tenant_id AND st.session_id = ss.id
		AND st.status = 'waitlisted')::integer`

func scanSession(row pgx.Row, tenantID string) (cls.Session, error) {
	ss := cls.Session{TenantID: tenantID}
	if err := row.Scan(&ss.ID, &ss.ClassID, &ss.StartsAt, &ss.Minutes, &ss.Status, &ss.Version, &ss.Booked, &ss.Waiting); err != nil {
		return cls.Session{}, err
	}
	ss.StartsAt = ss.StartsAt.UTC()
	return ss, nil
}

func listSessions(ctx context.Context, tx pgx.Tx, tenantID, q string, args ...any) ([]cls.Session, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cls.Session{}
	for rows.Next() {
		ss, err := scanSession(rows, tenantID)
		if err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// Session implements classes.Store.
func (s *Store) Session(ctx context.Context, tenantID, id string) (cls.Session, error) {
	if err := uuids(tenantID, id); err != nil {
		return cls.Session{}, err
	}
	var ss cls.Session
	err := s.read(ctx, tenantID, "session", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ss, err = scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM classes_sessions ss WHERE ss.tenant_id = $1 AND ss.id = $2`,
			tenantID, id), tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return cls.ErrNotFound
		}
		return err
	})
	return ss, err
}

// Sessions implements classes.Store.
func (s *Store) Sessions(ctx context.Context, tenantID string, from, to time.Time) ([]cls.Session, error) {
	if err := uuids(tenantID); err != nil {
		return nil, err
	}
	var out []cls.Session
	err := s.read(ctx, tenantID, "sessions", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listSessions(ctx, tx, tenantID, `SELECT `+sessionCols+` FROM classes_sessions ss WHERE ss.tenant_id = $1
			AND ss.starts_at >= $2 AND ss.starts_at < $3 ORDER BY ss.starts_at, ss.id`, tenantID, from, to)
		return err
	})
	return out, err
}

// ClassSessions implements classes.Store.
func (s *Store) ClassSessions(ctx context.Context, tenantID, classID string, from time.Time) ([]cls.Session, error) {
	if err := uuids(tenantID, classID); err != nil {
		return nil, err
	}
	var out []cls.Session
	err := s.read(ctx, tenantID, "class sessions", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listSessions(ctx, tx, tenantID, `SELECT `+sessionCols+` FROM classes_sessions ss WHERE ss.tenant_id = $1
			AND ss.class_id = $2 AND ss.status = 'scheduled' AND ss.starts_at >= $3 ORDER BY ss.starts_at, ss.id`, tenantID, classID, from)
		return err
	})
	return out, err
}

const seatCols = `id::text, session_id::text, class_id::text, attendee_ref::text, COALESCE(guardian_ref::text, ''),
	COALESCE(booked_by::text, ''), status, COALESCE(marked_by::text, ''), version, created_at, updated_at`

func scanSeat(row pgx.Row, tenantID string) (cls.Seat, error) {
	st := cls.Seat{TenantID: tenantID}
	if err := row.Scan(&st.ID, &st.SessionID, &st.ClassID, &st.AttendeeRef, &st.GuardianRef, &st.BookedBy, &st.Status, &st.MarkedBy,
		&st.Version, &st.CreatedAt, &st.UpdatedAt); err != nil {
		return cls.Seat{}, err
	}
	st.CreatedAt, st.UpdatedAt = st.CreatedAt.UTC(), st.UpdatedAt.UTC()
	return st, nil
}

func listSeats(ctx context.Context, tx pgx.Tx, tenantID, q string, args ...any) ([]cls.Seat, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cls.Seat{}
	for rows.Next() {
		st, err := scanSeat(rows, tenantID)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func checkSeat(st cls.Seat) error {
	if err := uuids(st.TenantID, st.ID, st.SessionID, st.ClassID, st.AttendeeRef); err != nil {
		return err
	}
	return optUUID(st.GuardianRef, st.BookedBy, st.MarkedBy)
}

// lockSession takes the session's row and returns its status and the
// seats taken.
func lockSession(ctx context.Context, tx pgx.Tx, tenantID, id string) (string, int, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM classes_sessions WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tenantID, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, cls.ErrNotFound
	}
	if err != nil {
		return "", 0, err
	}
	var taken int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM classes_seats WHERE tenant_id = $1 AND session_id = $2
		AND status IN ('booked', 'attended', 'no_show')`, tenantID, id).Scan(&taken); err != nil {
		return "", 0, err
	}
	return status, taken, nil
}

// Book implements classes.Store.
func (s *Store) Book(ctx context.Context, st cls.Seat, cap int, e audit.Event) (cls.Seat, error) {
	if err := checkSeat(st); err != nil {
		return cls.Seat{}, err
	}
	err := s.write(ctx, st.TenantID, e, "book", func(ctx context.Context, tx pgx.Tx) error {
		status, taken, err := lockSession(ctx, tx, st.TenantID, st.SessionID)
		if err != nil {
			return err
		}
		if status != cls.SessionScheduled {
			return cls.ErrConflict
		}
		st.Status = cls.SeatWaiting
		if taken < cap {
			st.Status = cls.SeatBooked
		}
		_, err = tx.Exec(ctx, `INSERT INTO classes_seats (id, tenant_id, session_id, class_id, attendee_ref, guardian_ref, booked_by,
			status, version, created_at, updated_at, synthetic) VALUES ($1, $2, $3, $4, $5, NULLIF($6::text, '')::uuid,
			NULLIF($7::text, '')::uuid, $8, $9, $10, $11, $12)`,
			st.ID, st.TenantID, st.SessionID, st.ClassID, st.AttendeeRef, st.GuardianRef, st.BookedBy, st.Status, st.Version,
			st.CreatedAt, st.UpdatedAt, s.synthetic)
		return err
	})
	if err != nil {
		return cls.Seat{}, err
	}
	return st, nil
}

func updateSeat(ctx context.Context, tx pgx.Tx, st cls.Seat) error {
	tag, err := tx.Exec(ctx, `UPDATE classes_seats SET status = $3, marked_by = NULLIF($4::text, '')::uuid, version = $5,
		updated_at = $6 WHERE tenant_id = $1 AND id = $2 AND version = $5 - 1`,
		st.TenantID, st.ID, st.Status, st.MarkedBy, st.Version, st.UpdatedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return cls.ErrConflict
	}
	return nil
}

// UpdateSeat implements classes.Store.
func (s *Store) UpdateSeat(ctx context.Context, st cls.Seat, e audit.Event) error {
	if err := checkSeat(st); err != nil {
		return err
	}
	return s.write(ctx, st.TenantID, e, "update seat", func(ctx context.Context, tx pgx.Tx) error {
		return updateSeat(ctx, tx, st)
	})
}

// fill books the waitlist in order while there is room; the session's
// row must be locked.
func fill(ctx context.Context, tx pgx.Tx, tenantID, sessionID string, taken, cap int, at time.Time) ([]cls.Seat, error) {
	if taken >= cap {
		return []cls.Seat{}, nil
	}
	return listSeats(ctx, tx, tenantID, `UPDATE classes_seats SET status = 'booked', version = version + 1, updated_at = $4
		WHERE tenant_id = $1 AND id IN (SELECT id FROM classes_seats WHERE tenant_id = $1 AND session_id = $2
			AND status = 'waitlisted' ORDER BY created_at, id LIMIT $3)
		RETURNING `+seatCols, tenantID, sessionID, cap-taken, at)
}

// CancelSeat implements classes.Store.
func (s *Store) CancelSeat(ctx context.Context, st cls.Seat, cap int, at time.Time, e audit.Event) ([]cls.Seat, error) {
	if err := checkSeat(st); err != nil {
		return nil, err
	}
	var out []cls.Seat
	err := s.write(ctx, st.TenantID, e, "cancel seat", func(ctx context.Context, tx pgx.Tx) error {
		if _, _, err := lockSession(ctx, tx, st.TenantID, st.SessionID); err != nil {
			return err
		}
		if err := updateSeat(ctx, tx, st); err != nil {
			return err
		}
		_, taken, err := lockSession(ctx, tx, st.TenantID, st.SessionID)
		if err != nil {
			return err
		}
		out, err = fill(ctx, tx, st.TenantID, st.SessionID, taken, cap, at)
		return err
	})
	return out, err
}

// Fill implements classes.Store.
func (s *Store) Fill(ctx context.Context, tenantID, sessionID string, cap int, at time.Time, e audit.Event) ([]cls.Seat, error) {
	if err := uuids(tenantID, sessionID); err != nil {
		return nil, err
	}
	var out []cls.Seat
	err := s.write(ctx, tenantID, e, "fill", func(ctx context.Context, tx pgx.Tx) error {
		_, taken, err := lockSession(ctx, tx, tenantID, sessionID)
		if err != nil {
			return err
		}
		out, err = fill(ctx, tx, tenantID, sessionID, taken, cap, at)
		return err
	})
	return out, err
}

// Seat implements classes.Store.
func (s *Store) Seat(ctx context.Context, tenantID, id string) (cls.Seat, error) {
	if err := uuids(tenantID, id); err != nil {
		return cls.Seat{}, err
	}
	var st cls.Seat
	err := s.read(ctx, tenantID, "seat", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		st, err = scanSeat(tx.QueryRow(ctx, `SELECT `+seatCols+` FROM classes_seats WHERE tenant_id = $1 AND id = $2`, tenantID, id),
			tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return cls.ErrNotFound
		}
		return err
	})
	return st, err
}

// Roster implements classes.Store.
func (s *Store) Roster(ctx context.Context, tenantID, sessionID string) ([]cls.Seat, error) {
	if err := uuids(tenantID, sessionID); err != nil {
		return nil, err
	}
	var out []cls.Seat
	err := s.read(ctx, tenantID, "roster", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listSeats(ctx, tx, tenantID, `SELECT `+seatCols+` FROM classes_seats WHERE tenant_id = $1 AND session_id = $2
			ORDER BY CASE WHEN status IN ('booked', 'attended', 'no_show') THEN 0 WHEN status = 'waitlisted' THEN 1 ELSE 2 END,
			created_at, id`, tenantID, sessionID)
		return err
	})
	return out, err
}

// AttendeeSeats implements classes.Store.
func (s *Store) AttendeeSeats(ctx context.Context, tenantID string, attendees []string, from, to time.Time) ([]cls.Seat, error) {
	if err := uuids(append([]string{tenantID}, attendees...)...); err != nil {
		return nil, err
	}
	var out []cls.Seat
	err := s.read(ctx, tenantID, "attendee seats", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listSeats(ctx, tx, tenantID, `SELECT st.id::text, st.session_id::text, st.class_id::text, st.attendee_ref::text,
			COALESCE(st.guardian_ref::text, ''), COALESCE(st.booked_by::text, ''), st.status, COALESCE(st.marked_by::text, ''),
			st.version, st.created_at, st.updated_at
			FROM classes_seats st JOIN classes_sessions ss ON ss.tenant_id = st.tenant_id AND ss.id = st.session_id
			WHERE st.tenant_id = $1 AND st.attendee_ref = ANY($2::text[]::uuid[]) AND ss.starts_at >= $3 AND ss.starts_at < $4
			ORDER BY ss.starts_at, st.id`, tenantID, attendees, from, to)
		return err
	})
	return out, err
}
