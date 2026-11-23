// Package stpg implements stafftime.Store on PostgreSQL, over the tables of
// migration 12001.
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the business, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Each write
// saves its pending audit record (audit_outbox) in the same transaction.
// Nothing is deleted.
package stpg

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
	"newmill-platform/internal/modules/stafftime"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("stpg: id is not a uuid")

// Store is a stafftime.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ stafftime.Store = (*Store)(nil)

// New returns a Store over pool. synthetic is written on every row it
// saves: true for tests and demo businesses.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	punchCols = `id::text, tenant_id::text, user_id::text, clock_in, clock_out, source, note, edited, created_by::text, created_at`

	openPunchSQL = `SELECT ` + punchCols + ` FROM stafftime_punches WHERE tenant_id = $1 AND user_id = $2 AND clock_out IS NULL`
	getPunchSQL  = `SELECT ` + punchCols + ` FROM stafftime_punches WHERE tenant_id = $1 AND id = $2`
	punchesSQL   = `SELECT ` + punchCols + ` FROM stafftime_punches
		WHERE tenant_id = $1 AND ($2::uuid IS NULL OR user_id = $2) AND clock_in >= $3 AND clock_in < $4
		ORDER BY clock_in, id`
	insertPunchSQL = `INSERT INTO stafftime_punches
		(id, tenant_id, user_id, clock_in, clock_out, source, note, edited, created_by, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
	closePunchSQL = `UPDATE stafftime_punches SET clock_out = $3, note = CASE WHEN $4 = '' THEN note ELSE $4 END
		WHERE tenant_id = $1 AND id = $2 AND clock_out IS NULL`
	editPunchSQL = `UPDATE stafftime_punches SET clock_in = $3, clock_out = $4, edited = true
		WHERE tenant_id = $1 AND id = $2 AND clock_in = $5 AND clock_out IS NOT DISTINCT FROM $6`
	insertEditSQL = `INSERT INTO stafftime_punch_edits
		(id, tenant_id, punch_id, edited_by, edited_at, reason, old_in, old_out, new_in, new_out, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`

	sheetCols = `tenant_id::text, user_id::text, to_char(period_start, 'YYYY-MM-DD'), to_char(period_end, 'YYYY-MM-DD'),
		status, submitted_at, COALESCE(approved_by::text, ''), approved_at, reopen_reason`
	sheetSQL    = `SELECT ` + sheetCols + ` FROM stafftime_timesheets WHERE tenant_id = $1 AND user_id = $2 AND period_start = $3`
	sheetsSQL   = `SELECT ` + sheetCols + ` FROM stafftime_timesheets WHERE tenant_id = $1 AND period_start = $2 ORDER BY user_id`
	putSheetSQL = `INSERT INTO stafftime_timesheets
		(tenant_id, user_id, period_start, period_end, status, submitted_at, approved_by, approved_at, reopen_reason, updated_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now(), $10)
		ON CONFLICT (tenant_id, user_id, period_start) DO UPDATE SET period_end = EXCLUDED.period_end,
			status = EXCLUDED.status, submitted_at = EXCLUDED.submitted_at, approved_by = EXCLUDED.approved_by,
			approved_at = EXCLUDED.approved_at, reopen_reason = EXCLUDED.reopen_reason, updated_at = now()`

	peopleSQL    = `SELECT user_id::text, payroll_ref FROM stafftime_people WHERE tenant_id = $1 AND payroll_ref IS NOT NULL`
	putPersonSQL = `INSERT INTO stafftime_people (tenant_id, user_id, payroll_ref, updated_at, synthetic)
		VALUES ($1, $2, $3, now(), $4)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET payroll_ref = EXCLUDED.payroll_ref, updated_at = now()`

	exportCols      = `id::text, tenant_id::text, to_char(period_start, 'YYYY-MM-DD'), to_char(period_end, 'YYYY-MM-DD'), created_by::text, created_at, rows, sha256, COALESCE(reexport_of::text, '')`
	getExportSQL    = `SELECT ` + exportCols + ` FROM stafftime_exports WHERE tenant_id = $1 AND id = $2`
	insertExportSQL = `INSERT INTO stafftime_exports
		(id, tenant_id, period_start, period_end, created_by, created_at, rows, sha256, reexport_of, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
)

func checkIDs(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// read runs fn in the tenant's transaction, read only in effect.
func (s *Store) read(ctx context.Context, tenantID string, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, fn)
}

// write runs fn and saves e with it, in one transaction.
func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, fn func(context.Context, pgx.Tx) error) error {
	if e.TenantID != tenantID {
		return errors.New("stpg: audit event is for another business")
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
}

func scanPunch(row pgx.Row) (stafftime.Punch, error) {
	var p stafftime.Punch
	var out *time.Time
	err := row.Scan(&p.ID, &p.TenantID, &p.UserID, &p.In, &out, &p.Source, &p.Note, &p.Edited, &p.CreatedBy, &p.CreatedAt)
	if out != nil {
		o := out.UTC()
		p.Out = &o
	}
	p.In, p.CreatedAt = p.In.UTC(), p.CreatedAt.UTC()
	return p, err
}

// OpenPunch implements stafftime.Store.
func (s *Store) OpenPunch(ctx context.Context, tenantID, userID string) (*stafftime.Punch, error) {
	if err := checkIDs(userID); err != nil {
		return nil, err
	}
	var out *stafftime.Punch
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		p, err := scanPunch(tx.QueryRow(ctx, openPunchSQL, tenantID, userID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &p
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("stpg: open punch: %w", err)
	}
	return out, nil
}

// GetPunch implements stafftime.Store.
func (s *Store) GetPunch(ctx context.Context, tenantID, id string) (stafftime.Punch, error) {
	if err := checkIDs(id); err != nil {
		return stafftime.Punch{}, stafftime.ErrNotFound
	}
	var p stafftime.Punch
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scanPunch(tx.QueryRow(ctx, getPunchSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return stafftime.Punch{}, stafftime.ErrNotFound
	}
	if err != nil {
		return stafftime.Punch{}, fmt.Errorf("stpg: get punch: %w", err)
	}
	return p, nil
}

// Punches implements stafftime.Store.
func (s *Store) Punches(ctx context.Context, tenantID, userID string, from, to time.Time) ([]stafftime.Punch, error) {
	if userID != "" {
		if err := checkIDs(userID); err != nil {
			return nil, err
		}
	}
	out := []stafftime.Punch{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, punchesSQL, tenantID, nilIfEmpty(userID), from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPunch(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("stpg: punches: %w", err)
	}
	return out, nil
}

// InsertPunch implements stafftime.Store.
func (s *Store) InsertPunch(ctx context.Context, p stafftime.Punch, e audit.Event) error {
	if err := checkIDs(p.ID, p.TenantID, p.UserID, p.CreatedBy); err != nil {
		return err
	}
	err := s.write(ctx, p.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertPunchSQL, p.ID, p.TenantID, p.UserID, p.In, p.Out, p.Source, p.Note, p.Edited,
			p.CreatedBy, p.CreatedAt, s.synthetic)
		return err
	})
	switch {
	case err == nil:
		return nil
	case isUnique(err):
		return stafftime.ErrConflict
	default:
		return fmt.Errorf("stpg: insert punch: %w", err)
	}
}

// ClosePunch implements stafftime.Store.
func (s *Store) ClosePunch(ctx context.Context, tenantID, id string, out time.Time, note string, e audit.Event) error {
	if err := checkIDs(tenantID, id); err != nil {
		return err
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, closePunchSQL, tenantID, id, out, note)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return stafftime.ErrConflict
		}
		return nil
	})
	if err != nil && !errors.Is(err, stafftime.ErrConflict) {
		return fmt.Errorf("stpg: close punch: %w", err)
	}
	return err
}

// EditPunch implements stafftime.Store. The update matches the old times,
// so an edit made from a stale read changes nothing and answers conflict.
func (s *Store) EditPunch(ctx context.Context, ed stafftime.Edit, e audit.Event) error {
	if err := checkIDs(ed.ID, ed.TenantID, ed.PunchID, ed.By); err != nil {
		return err
	}
	err := s.write(ctx, ed.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, editPunchSQL, ed.TenantID, ed.PunchID, ed.NewIn, ed.NewOut, ed.OldIn, ed.OldOut)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return stafftime.ErrConflict
		}
		_, err = tx.Exec(ctx, insertEditSQL, ed.ID, ed.TenantID, ed.PunchID, ed.By, ed.At, ed.Reason, ed.OldIn, ed.OldOut,
			ed.NewIn, ed.NewOut, s.synthetic)
		return err
	})
	switch {
	case err == nil, errors.Is(err, stafftime.ErrConflict):
		return err
	case isUnique(err):
		return stafftime.ErrConflict
	default:
		return fmt.Errorf("stpg: edit punch: %w", err)
	}
}

func scanSheet(row pgx.Row) (stafftime.SheetRow, error) {
	var r stafftime.SheetRow
	var status string
	err := row.Scan(&r.TenantID, &r.UserID, &r.PeriodStart, &r.PeriodEnd, &status, &r.SubmittedAt, &r.ApprovedBy, &r.ApprovedAt, &r.ReopenReason)
	r.Status = stafftime.Status(status)
	for _, t := range []**time.Time{&r.SubmittedAt, &r.ApprovedAt} {
		if *t != nil {
			u := (*t).UTC()
			*t = &u
		}
	}
	return r, err
}

// Sheet implements stafftime.Store.
func (s *Store) Sheet(ctx context.Context, tenantID, userID, periodStart string) (stafftime.SheetRow, bool, error) {
	if err := checkIDs(userID); err != nil {
		return stafftime.SheetRow{}, false, err
	}
	var r stafftime.SheetRow
	found := false
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanSheet(tx.QueryRow(ctx, sheetSQL, tenantID, userID, periodStart))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil {
		return stafftime.SheetRow{}, false, fmt.Errorf("stpg: sheet: %w", err)
	}
	return r, found, nil
}

// Sheets implements stafftime.Store.
func (s *Store) Sheets(ctx context.Context, tenantID, periodStart string) ([]stafftime.SheetRow, error) {
	out := []stafftime.SheetRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sheetsSQL, tenantID, periodStart)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanSheet(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("stpg: sheets: %w", err)
	}
	return out, nil
}

// PutSheet implements stafftime.Store.
func (s *Store) PutSheet(ctx context.Context, r stafftime.SheetRow, e audit.Event) error {
	if err := checkIDs(r.TenantID, r.UserID); err != nil {
		return err
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, putSheetSQL, r.TenantID, r.UserID, r.PeriodStart, r.PeriodEnd, string(r.Status), r.SubmittedAt,
			nilIfEmpty(r.ApprovedBy), r.ApprovedAt, r.ReopenReason, s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("stpg: put sheet: %w", err)
	}
	return nil
}

// People implements stafftime.Store.
func (s *Store) People(ctx context.Context, tenantID string) (map[string]string, error) {
	out := map[string]string{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, peopleSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u, ref string
			if err := rows.Scan(&u, &ref); err != nil {
				return err
			}
			out[u] = ref
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("stpg: people: %w", err)
	}
	return out, nil
}

// PutPerson implements stafftime.Store.
func (s *Store) PutPerson(ctx context.Context, tenantID, userID, ref string, e audit.Event) error {
	if err := checkIDs(tenantID, userID); err != nil {
		return err
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, putPersonSQL, tenantID, userID, nilIfEmpty(ref), s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("stpg: put person: %w", err)
	}
	return nil
}

// InsertExport implements stafftime.Store.
func (s *Store) InsertExport(ctx context.Context, x stafftime.Export, e audit.Event) error {
	if err := checkIDs(x.ID, x.TenantID, x.CreatedBy); err != nil {
		return err
	}
	if x.ReexportOf != "" {
		if err := checkIDs(x.ReexportOf); err != nil {
			return err
		}
	}
	err := s.write(ctx, x.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertExportSQL, x.ID, x.TenantID, x.PeriodStart, x.PeriodEnd, x.CreatedBy, x.CreatedAt,
			x.Rows, x.SHA256, nilIfEmpty(x.ReexportOf), s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("stpg: insert export: %w", err)
	}
	return nil
}

// GetExport implements stafftime.Store.
func (s *Store) GetExport(ctx context.Context, tenantID, id string) (stafftime.Export, error) {
	if err := checkIDs(id); err != nil {
		return stafftime.Export{}, stafftime.ErrNotFound
	}
	var x stafftime.Export
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, getExportSQL, tenantID, id).Scan(&x.ID, &x.TenantID, &x.PeriodStart, &x.PeriodEnd,
			&x.CreatedBy, &x.CreatedAt, &x.Rows, &x.SHA256, &x.ReexportOf)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return stafftime.Export{}, stafftime.ErrNotFound
	}
	if err != nil {
		return stafftime.Export{}, fmt.Errorf("stpg: get export: %w", err)
	}
	x.CreatedAt = x.CreatedAt.UTC()
	return x, nil
}
