// Package conpg implements construction.Store on PostgreSQL, over the
// tables of migration 21001.
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the business, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Each write
// saves its pending audit record (audit_outbox) in the same transaction.
// Nothing is deleted.
package conpg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/construction"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("conpg: id is not a uuid")

// Store is a construction.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ construction.Store = (*Store)(nil)

// New returns a Store over pool. synthetic is written on every row it
// saves: true for tests and demo businesses.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	siteCols      = `id::text, tenant_id::text, name, status, COALESCE(customer_id::text, ''), info_enc, leads, created_by::text, created_at, updated_at`
	getSiteSQL    = `SELECT ` + siteCols + ` FROM construction_sites WHERE tenant_id = $1 AND id = $2`
	sitesSQL      = `SELECT ` + siteCols + ` FROM construction_sites WHERE tenant_id = $1 ORDER BY lower(name), id`
	insertSiteSQL = `INSERT INTO construction_sites
		(id, tenant_id, name, status, customer_id, info_enc, leads, created_by, created_at, updated_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
	updateSiteSQL = `UPDATE construction_sites SET name = $3, status = $4, customer_id = $5, info_enc = $6, leads = $7, updated_at = $8
		WHERE tenant_id = $1 AND id = $2`

	logCols   = `id::text, tenant_id::text, site_id::text, to_char(log_date, 'YYYY-MM-DD'), author_id::text, status, weather, text_enc, version, created_at, updated_at`
	getLogSQL = `SELECT ` + logCols + ` FROM construction_logs WHERE tenant_id = $1 AND id = $2`
	logsSQL   = `SELECT ` + logCols + ` FROM construction_logs
		WHERE tenant_id = $1 AND ($2::uuid IS NULL OR site_id = $2) AND ($3::uuid IS NULL OR author_id = $3)
		AND ($4::text IS NULL OR status = $4) AND ($5::date IS NULL OR log_date >= $5) AND ($6::date IS NULL OR log_date <= $6)
		ORDER BY log_date DESC, updated_at DESC, id LIMIT $7`
	insertLogSQL = `INSERT INTO construction_logs
		(id, tenant_id, site_id, log_date, author_id, status, weather, text_enc, version, created_at, updated_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`
	updateLogSQL = `UPDATE construction_logs SET status = $3, weather = $4, text_enc = $5, version = $6, updated_at = $7
		WHERE tenant_id = $1 AND id = $2 AND version = $6 - 1`
	insertRevSQL = `INSERT INTO construction_log_revisions
		(tenant_id, log_id, version, weather, text_enc, edited_by, edited_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	revsSQL = `SELECT tenant_id::text, log_id::text, version, weather, text_enc, edited_by::text, edited_at
		FROM construction_log_revisions WHERE tenant_id = $1 AND log_id = $2 ORDER BY version`

	checkCols   = `id::text, tenant_id::text, site_id::text, to_char(check_date, 'YYYY-MM-DD'), by_id::text, talk_held, incident, text_enc, created_at`
	getCheckSQL = `SELECT ` + checkCols + ` FROM construction_checks WHERE tenant_id = $1 AND id = $2`
	checksSQL   = `SELECT ` + checkCols + ` FROM construction_checks
		WHERE tenant_id = $1 AND ($2::uuid IS NULL OR site_id = $2) AND ($3::date IS NULL OR check_date >= $3) AND ($4::date IS NULL OR check_date <= $4)
		ORDER BY check_date DESC, created_at DESC, id LIMIT $5`
	insertCheckSQL = `INSERT INTO construction_checks
		(id, tenant_id, site_id, check_date, by_id, talk_held, incident, text_enc, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	hazardCols = `id::text, tenant_id::text, check_id::text, site_id::text, kind, custom, position, severity, action_enc, status, by_id::text, created_at,
		COALESCE(cleared_by::text, ''), cleared_at`
	getHazardSQL    = `SELECT ` + hazardCols + ` FROM construction_hazards WHERE tenant_id = $1 AND id = $2`
	checkHazardsSQL = `SELECT ` + hazardCols + ` FROM construction_hazards WHERE tenant_id = $1 AND check_id = $2 ORDER BY created_at, check_id, position`
	presentSQL      = `SELECT ` + hazardCols + ` FROM construction_hazards
		WHERE tenant_id = $1 AND status = 'present' AND ($2::uuid IS NULL OR site_id = $2) ORDER BY created_at, check_id, position`
	insertHazardSQL = `INSERT INTO construction_hazards
		(id, tenant_id, check_id, site_id, kind, custom, position, severity, action_enc, status, by_id, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`
	clearHazardSQL = `UPDATE construction_hazards SET status = 'cleared', cleared_by = $3, cleared_at = $4
		WHERE tenant_id = $1 AND id = $2 AND status = 'present'`

	noteCols      = `id::text, tenant_id::text, COALESCE(site_id::text, ''), text_enc, posted_by::text, posted_at, COALESCE(removed_by::text, ''), removed_at`
	getNoteSQL    = `SELECT ` + noteCols + ` FROM construction_notes WHERE tenant_id = $1 AND id = $2`
	activeNoteSQL = `SELECT ` + noteCols + ` FROM construction_notes
		WHERE tenant_id = $1 AND removed_at IS NULL AND ($2::uuid IS NULL OR site_id = $2 OR site_id IS NULL)
		ORDER BY posted_at DESC, id`
	insertNoteSQL = `INSERT INTO construction_notes (id, tenant_id, site_id, text_enc, posted_by, posted_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`
	removeNoteSQL = `UPDATE construction_notes SET removed_by = $3, removed_at = $4
		WHERE tenant_id = $1 AND id = $2 AND removed_at IS NULL`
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

func (s *Store) read(ctx context.Context, tenantID string, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, fn)
}

func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	if e.TenantID != tenantID {
		return errors.New("conpg: audit event is for another business")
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

// exec runs one statement and maps no row touched to miss.
func exec(ctx context.Context, tx pgx.Tx, miss error, sql string, args ...any) error {
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return miss
	}
	return nil
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func weather(w []string) []string {
	if w == nil {
		return []string{}
	}
	return w
}

// --- sites ---

func scanSite(row pgx.Row) (construction.SiteRow, error) {
	var r construction.SiteRow
	var leads []byte
	if err := row.Scan(&r.ID, &r.TenantID, &r.Name, &r.Status, &r.CustomerID, &r.Sealed, &leads, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return r, err
	}
	if err := json.Unmarshal(leads, &r.Leads); err != nil {
		return r, err
	}
	r.CreatedAt, r.UpdatedAt = utc(r.CreatedAt), utc(r.UpdatedAt)
	return r, nil
}

func leadsJSON(l []construction.Lead) ([]byte, error) {
	if l == nil {
		l = []construction.Lead{}
	}
	return json.Marshal(l)
}

// InsertSite implements construction.Store.
func (s *Store) InsertSite(ctx context.Context, r construction.SiteRow, e audit.Event) error {
	if err := checkIDs(r.ID, r.CreatedBy); err != nil {
		return err
	}
	leads, err := leadsJSON(r.Leads)
	if err != nil {
		return err
	}
	err = s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertSiteSQL, r.ID, r.TenantID, r.Name, r.Status, nilIfEmpty(r.CustomerID), r.Sealed, leads,
			r.CreatedBy, r.CreatedAt, r.UpdatedAt, s.synthetic)
		return err
	})
	if isUnique(err) {
		return construction.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("conpg: insert site: %w", err)
	}
	return nil
}

// UpdateSite implements construction.Store.
func (s *Store) UpdateSite(ctx context.Context, r construction.SiteRow, e audit.Event) error {
	if err := checkIDs(r.ID); err != nil {
		return construction.ErrNotFound
	}
	leads, err := leadsJSON(r.Leads)
	if err != nil {
		return err
	}
	err = s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		return exec(ctx, tx, construction.ErrNotFound, updateSiteSQL, r.TenantID, r.ID, r.Name, r.Status, nilIfEmpty(r.CustomerID),
			r.Sealed, leads, r.UpdatedAt)
	})
	switch {
	case isUnique(err):
		return construction.ErrConflict
	case errors.Is(err, construction.ErrNotFound):
		return construction.ErrNotFound
	case err != nil:
		return fmt.Errorf("conpg: update site: %w", err)
	}
	return nil
}

// GetSite implements construction.Store.
func (s *Store) GetSite(ctx context.Context, tenantID, id string) (construction.SiteRow, error) {
	if err := checkIDs(id); err != nil {
		return construction.SiteRow{}, construction.ErrNotFound
	}
	var r construction.SiteRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanSite(tx.QueryRow(ctx, getSiteSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return construction.SiteRow{}, construction.ErrNotFound
	}
	if err != nil {
		return construction.SiteRow{}, fmt.Errorf("conpg: get site: %w", err)
	}
	return r, nil
}

// Sites implements construction.Store.
func (s *Store) Sites(ctx context.Context, tenantID string) ([]construction.SiteRow, error) {
	out := []construction.SiteRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sitesSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanSite(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: sites: %w", err)
	}
	return out, nil
}

// --- logs ---

func scanLog(row pgx.Row) (construction.LogRow, error) {
	var r construction.LogRow
	err := row.Scan(&r.ID, &r.TenantID, &r.SiteID, &r.Date, &r.AuthorID, &r.Status, &r.Weather, &r.Sealed, &r.Version, &r.CreatedAt, &r.UpdatedAt)
	r.CreatedAt, r.UpdatedAt = utc(r.CreatedAt), utc(r.UpdatedAt)
	return r, err
}

// InsertLog implements construction.Store.
func (s *Store) InsertLog(ctx context.Context, r construction.LogRow, e audit.Event) error {
	if err := checkIDs(r.ID, r.SiteID, r.AuthorID); err != nil {
		return err
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertLogSQL, r.ID, r.TenantID, r.SiteID, r.Date, r.AuthorID, r.Status, weather(r.Weather), r.Sealed,
			r.Version, r.CreatedAt, r.UpdatedAt, s.synthetic)
		return err
	})
	if isUnique(err) {
		return construction.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("conpg: insert log: %w", err)
	}
	return nil
}

// UpdateLog implements construction.Store.
func (s *Store) UpdateLog(ctx context.Context, r construction.LogRow, rev *construction.RevisionRow, e audit.Event) error {
	if err := checkIDs(r.ID); err != nil {
		return construction.ErrNotFound
	}
	if rev != nil {
		if err := checkIDs(rev.EditedBy); err != nil {
			return err
		}
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		if rev != nil {
			if _, err := tx.Exec(ctx, insertRevSQL, r.TenantID, r.ID, rev.Version, weather(rev.Weather), rev.Sealed,
				rev.EditedBy, rev.EditedAt, s.synthetic); err != nil {
				return err
			}
		}
		return exec(ctx, tx, construction.ErrConflict, updateLogSQL, r.TenantID, r.ID, r.Status, weather(r.Weather), r.Sealed, r.Version, r.UpdatedAt)
	})
	switch {
	case errors.Is(err, construction.ErrConflict) || isUnique(err):
		// A stale version: either the row moved on or its revision exists.
		return construction.ErrConflict
	case err != nil:
		return fmt.Errorf("conpg: update log: %w", err)
	}
	return nil
}

// GetLog implements construction.Store.
func (s *Store) GetLog(ctx context.Context, tenantID, id string) (construction.LogRow, error) {
	if err := checkIDs(id); err != nil {
		return construction.LogRow{}, construction.ErrNotFound
	}
	var r construction.LogRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanLog(tx.QueryRow(ctx, getLogSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return construction.LogRow{}, construction.ErrNotFound
	}
	if err != nil {
		return construction.LogRow{}, fmt.Errorf("conpg: get log: %w", err)
	}
	return r, nil
}

// Logs implements construction.Store.
func (s *Store) Logs(ctx context.Context, tenantID string, f construction.LogFilter) ([]construction.LogRow, error) {
	for _, id := range []string{f.SiteID, f.AuthorID} {
		if id != "" {
			if err := checkIDs(id); err != nil {
				return nil, err
			}
		}
	}
	limit := f.Limit
	if limit <= 0 || limit > construction.MaxListLimit {
		limit = construction.MaxListLimit
	}
	out := []construction.LogRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, logsSQL, tenantID, nilIfEmpty(f.SiteID), nilIfEmpty(f.AuthorID), nilIfEmpty(f.Status),
			nilIfEmpty(f.From), nilIfEmpty(f.To), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanLog(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: logs: %w", err)
	}
	return out, nil
}

// Revisions implements construction.Store.
func (s *Store) Revisions(ctx context.Context, tenantID, logID string) ([]construction.RevisionRow, error) {
	if err := checkIDs(logID); err != nil {
		return nil, err
	}
	out := []construction.RevisionRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, revsSQL, tenantID, logID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r construction.RevisionRow
			if err := rows.Scan(&r.TenantID, &r.LogID, &r.Version, &r.Weather, &r.Sealed, &r.EditedBy, &r.EditedAt); err != nil {
				return err
			}
			r.EditedAt = utc(r.EditedAt)
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: revisions: %w", err)
	}
	return out, nil
}

// --- checks and hazards ---

func scanCheck(row pgx.Row) (construction.CheckRow, error) {
	var r construction.CheckRow
	err := row.Scan(&r.ID, &r.TenantID, &r.SiteID, &r.Date, &r.ByID, &r.TalkHeld, &r.Incident, &r.Sealed, &r.CreatedAt)
	r.CreatedAt = utc(r.CreatedAt)
	return r, err
}

func scanHazard(row pgx.Row) (construction.HazardRow, error) {
	var h construction.HazardRow
	err := row.Scan(&h.ID, &h.TenantID, &h.CheckID, &h.SiteID, &h.Kind, &h.Custom, &h.Position, &h.Severity, &h.Sealed, &h.Status, &h.ByID,
		&h.CreatedAt, &h.ClearedBy, &h.ClearedAt)
	h.CreatedAt, h.ClearedAt = utc(h.CreatedAt), utcPtr(h.ClearedAt)
	return h, err
}

func queryHazards(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]construction.HazardRow, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []construction.HazardRow{}
	for rows.Next() {
		h, err := scanHazard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// InsertCheck implements construction.Store.
func (s *Store) InsertCheck(ctx context.Context, r construction.CheckRow, hz []construction.HazardRow, e audit.Event) error {
	if err := checkIDs(r.ID, r.SiteID, r.ByID); err != nil {
		return err
	}
	for _, h := range hz {
		if err := checkIDs(h.ID, h.ByID); err != nil {
			return err
		}
		if h.CheckID != r.ID || h.SiteID != r.SiteID || h.TenantID != r.TenantID {
			return errors.New("conpg: hazard is not the check's")
		}
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertCheckSQL, r.ID, r.TenantID, r.SiteID, r.Date, r.ByID, r.TalkHeld, r.Incident, r.Sealed,
			r.CreatedAt, s.synthetic); err != nil {
			return err
		}
		for _, h := range hz {
			if _, err := tx.Exec(ctx, insertHazardSQL, h.ID, h.TenantID, h.CheckID, h.SiteID, h.Kind, h.Custom, h.Position, h.Severity, h.Sealed,
				h.Status, h.ByID, h.CreatedAt, s.synthetic); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("conpg: insert check: %w", err)
	}
	return nil
}

// GetCheck implements construction.Store.
func (s *Store) GetCheck(ctx context.Context, tenantID, id string) (construction.CheckRow, []construction.HazardRow, error) {
	if err := checkIDs(id); err != nil {
		return construction.CheckRow{}, nil, construction.ErrNotFound
	}
	var r construction.CheckRow
	var hz []construction.HazardRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if r, err = scanCheck(tx.QueryRow(ctx, getCheckSQL, tenantID, id)); err != nil {
			return err
		}
		hz, err = queryHazards(ctx, tx, checkHazardsSQL, tenantID, id)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return construction.CheckRow{}, nil, construction.ErrNotFound
	}
	if err != nil {
		return construction.CheckRow{}, nil, fmt.Errorf("conpg: get check: %w", err)
	}
	return r, hz, nil
}

// Checks implements construction.Store.
func (s *Store) Checks(ctx context.Context, tenantID, siteID, from, to string, limit int) ([]construction.CheckRow, error) {
	if siteID != "" {
		if err := checkIDs(siteID); err != nil {
			return nil, err
		}
	}
	if limit <= 0 || limit > construction.MaxListLimit {
		limit = construction.MaxListLimit
	}
	out := []construction.CheckRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, checksSQL, tenantID, nilIfEmpty(siteID), nilIfEmpty(from), nilIfEmpty(to), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanCheck(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: checks: %w", err)
	}
	return out, nil
}

// GetHazard implements construction.Store.
func (s *Store) GetHazard(ctx context.Context, tenantID, id string) (construction.HazardRow, error) {
	if err := checkIDs(id); err != nil {
		return construction.HazardRow{}, construction.ErrNotFound
	}
	var h construction.HazardRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		h, err = scanHazard(tx.QueryRow(ctx, getHazardSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return construction.HazardRow{}, construction.ErrNotFound
	}
	if err != nil {
		return construction.HazardRow{}, fmt.Errorf("conpg: get hazard: %w", err)
	}
	return h, nil
}

// PresentHazards implements construction.Store.
func (s *Store) PresentHazards(ctx context.Context, tenantID, siteID string) ([]construction.HazardRow, error) {
	if siteID != "" {
		if err := checkIDs(siteID); err != nil {
			return nil, err
		}
	}
	var out []construction.HazardRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = queryHazards(ctx, tx, presentSQL, tenantID, nilIfEmpty(siteID))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: present hazards: %w", err)
	}
	return out, nil
}

// ClearHazard implements construction.Store.
func (s *Store) ClearHazard(ctx context.Context, tenantID, id, by string, at time.Time, e audit.Event) error {
	if err := checkIDs(id, by); err != nil {
		return construction.ErrNotFound
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		return exec(ctx, tx, construction.ErrConflict, clearHazardSQL, tenantID, id, by, at)
	})
	if errors.Is(err, construction.ErrConflict) {
		return construction.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("conpg: clear hazard: %w", err)
	}
	return nil
}

// --- notes ---

func scanNote(row pgx.Row) (construction.NoteRow, error) {
	var r construction.NoteRow
	err := row.Scan(&r.ID, &r.TenantID, &r.SiteID, &r.Sealed, &r.PostedBy, &r.PostedAt, &r.RemovedBy, &r.RemovedAt)
	r.PostedAt, r.RemovedAt = utc(r.PostedAt), utcPtr(r.RemovedAt)
	return r, err
}

// InsertNote implements construction.Store.
func (s *Store) InsertNote(ctx context.Context, r construction.NoteRow, e audit.Event) error {
	if err := checkIDs(r.ID, r.PostedBy); err != nil {
		return err
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertNoteSQL, r.ID, r.TenantID, nilIfEmpty(r.SiteID), r.Sealed, r.PostedBy, r.PostedAt, s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("conpg: insert note: %w", err)
	}
	return nil
}

// GetNote implements construction.Store.
func (s *Store) GetNote(ctx context.Context, tenantID, id string) (construction.NoteRow, error) {
	if err := checkIDs(id); err != nil {
		return construction.NoteRow{}, construction.ErrNotFound
	}
	var r construction.NoteRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanNote(tx.QueryRow(ctx, getNoteSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return construction.NoteRow{}, construction.ErrNotFound
	}
	if err != nil {
		return construction.NoteRow{}, fmt.Errorf("conpg: get note: %w", err)
	}
	return r, nil
}

// ActiveNotes implements construction.Store.
func (s *Store) ActiveNotes(ctx context.Context, tenantID, siteID string) ([]construction.NoteRow, error) {
	if siteID != "" {
		if err := checkIDs(siteID); err != nil {
			return nil, err
		}
	}
	out := []construction.NoteRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, activeNoteSQL, tenantID, nilIfEmpty(siteID))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanNote(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("conpg: notes: %w", err)
	}
	return out, nil
}

// RemoveNote implements construction.Store.
func (s *Store) RemoveNote(ctx context.Context, tenantID, id, by string, at time.Time, e audit.Event) error {
	if err := checkIDs(id, by); err != nil {
		return construction.ErrNotFound
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		return exec(ctx, tx, construction.ErrConflict, removeNoteSQL, tenantID, id, by, at)
	})
	if errors.Is(err, construction.ErrConflict) {
		return construction.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("conpg: remove note: %w", err)
	}
	return nil
}
