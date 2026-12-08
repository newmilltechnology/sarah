// Package kitpg implements recordkit.Store on PostgreSQL, over one
// module's table as recordkit.TableSQL makes it.
//
// The table's name is the module's, checked against the module-name
// pattern before any SQL is built, so no caller text reaches a statement;
// every value is a bind parameter. Every method checks its ids before any
// query, runs inside tenancy.WithTenant for the business, and filters by
// tenant_id as well as row level security. Each write saves its pending
// audit record (audit_outbox) in the same transaction. A guarded write
// takes a transaction-scoped advisory lock on its scope first, so two
// writes to one scope (a part's stock, a run's bookings) run one at a time.
// Nothing is deleted.
package kitpg

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("kitpg: id is not a uuid")

var moduleRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

// Store is a recordkit.Store over one module's table.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
	table     string
	sql       statements
}

type statements struct {
	get, list, listAll, insert, update, scope, scopeAll string
}

var _ recordkit.Store = (*Store)(nil)

// New returns a Store over module's table. synthetic is written on every
// row. A malformed module name is an error.
func New(pool tenancy.Pool, module string, synthetic bool) (*Store, error) {
	if !moduleRE.MatchString(module) || pool == nil {
		return nil, errors.New("kitpg: bad module")
	}
	t := recordkit.TableName(module)
	cols := `id::text, tenant_id::text, kind, COALESCE(parent_id::text, ''), ref_type, COALESCE(ref_id::text, ''), status,
		COALESCE(to_char(day, 'YYYY-MM-DD'), ''), COALESCE(to_char(day_end, 'YYYY-MM-DD'), ''), qty, fields_enc, version,
		created_by::text, created_at, updated_at`
	// A page is at most MaxList; a view's or a rule's read (Query.All, and
	// every guard scope) is the whole set.
	every := ` ORDER BY day NULLS FIRST, created_at, id`
	order := every + ` LIMIT ` + fmt.Sprint(recordkit.MaxList)
	where := ` WHERE tenant_id = $1 AND kind = $2
			AND ($3::uuid IS NULL OR parent_id = $3) AND ($4 = '' OR ref_type = $4) AND ($5::uuid IS NULL OR ref_id = $5)`
	return &Store{pool: pool, synthetic: synthetic, table: t, sql: statements{
		get:     `SELECT ` + cols + ` FROM ` + t + ` WHERE tenant_id = $1 AND id = $2`,
		list:    `SELECT ` + cols + ` FROM ` + t + where + order,
		listAll: `SELECT ` + cols + ` FROM ` + t + where + every,
		insert: `INSERT INTO ` + t + ` (id, tenant_id, kind, parent_id, ref_type, ref_id, status, day, day_end, qty, fields_enc,
			version, created_by, created_at, updated_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		update: `UPDATE ` + t + ` SET ref_type = $3, ref_id = $4, status = $5, day = $6, day_end = $7, qty = $8, fields_enc = $9,
			version = $10, updated_at = $11 WHERE tenant_id = $1 AND id = $2 AND version = $10 - 1`,
		scope:    `SELECT ` + cols + ` FROM ` + t + ` WHERE tenant_id = $1 AND kind = $2 AND parent_id = $3` + every,
		scopeAll: `SELECT ` + cols + ` FROM ` + t + ` WHERE tenant_id = $1 AND kind = $2` + every,
	}}, nil
}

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

func scan(row pgx.Row) (recordkit.Row, error) {
	var r recordkit.Row
	err := row.Scan(&r.ID, &r.TenantID, &r.Kind, &r.ParentID, &r.RefType, &r.RefID, &r.Status, &r.Day, &r.DayEnd, &r.Qty, &r.Sealed,
		&r.Version, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt)
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
	return r, err
}

func collect(rows pgx.Rows) ([]recordkit.Row, error) {
	defer rows.Close()
	out := []recordkit.Row{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) read(ctx context.Context, tenantID string, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, fn)
}

// guard takes the scope's lock and runs its check on the scope's rows.
func (s *Store) guard(ctx context.Context, tx pgx.Tx, tenantID string, g *recordkit.Guard) error {
	if g == nil {
		return nil
	}
	key := s.table + ":" + tenantID + ":" + g.Kind
	if !g.All {
		if err := checkIDs(g.ParentID); err != nil {
			return err
		}
		key += ":" + g.ParentID
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return err
	}
	// The children's scopes, after the record's own: a child's write takes
	// only its own scope's lock, so the order never deadlocks.
	var sc recordkit.Scope
	for _, c := range g.Children {
		if err := checkIDs(g.ID); err != nil {
			return err
		}
		ckey := s.table + ":" + tenantID + ":" + c.Kind
		if !c.All {
			ckey += ":" + g.ID
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, ckey); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, s.sql.scope, tenantID, c.Kind, g.ID)
		if err != nil {
			return err
		}
		got, err := collect(rows)
		if err != nil {
			return err
		}
		sc.Children = append(sc.Children, got...)
	}
	// The parent, read after every lock is held.
	if g.ParentID != "" {
		rows, err := tx.Query(ctx, s.sql.get, tenantID, g.ParentID)
		if err != nil {
			return err
		}
		got, err := collect(rows)
		if err != nil {
			return err
		}
		if len(got) != 1 {
			return recordkit.ErrNotFound
		}
		sc.Parent = &got[0]
	}
	var rows pgx.Rows
	var err error
	if g.All {
		rows, err = tx.Query(ctx, s.sql.scopeAll, tenantID, g.Kind)
	} else {
		rows, err = tx.Query(ctx, s.sql.scope, tenantID, g.Kind, g.ParentID)
	}
	if err != nil {
		return err
	}
	sib, err := collect(rows)
	if err != nil {
		return err
	}
	sc.Siblings = sib
	return g.Check(sc)
}

// ruleErr is a guard's refusal, passed back as it is.
type ruleErr struct{ err error }

func (e ruleErr) Error() string { return "kitpg: refused by the module's rule" }

func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, g *recordkit.Guard, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	if e.TenantID != tenantID {
		return errors.New("kitpg: audit event is for another business")
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.guard(ctx, tx, tenantID, g); err != nil {
			return ruleErr{err}
		}
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
}

func refused(err error) (error, bool) {
	var re ruleErr
	if errors.As(err, &re) {
		return re.err, true
	}
	return nil, false
}

// Insert implements recordkit.Store.
func (s *Store) Insert(ctx context.Context, r recordkit.Row, e audit.Event, g *recordkit.Guard) error {
	if err := checkIDs(r.ID, r.CreatedBy); err != nil {
		return err
	}
	if r.ParentID != "" || r.RefID != "" {
		for _, id := range []string{r.ParentID, r.RefID} {
			if id != "" && !ids.IsUUID(id) {
				return ErrBadID
			}
		}
	}
	err := s.write(ctx, r.TenantID, e, g, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, s.sql.insert, r.ID, r.TenantID, r.Kind, nilIfEmpty(r.ParentID), r.RefType, nilIfEmpty(r.RefID), r.Status,
			nilIfEmpty(r.Day), nilIfEmpty(r.DayEnd), r.Qty, r.Sealed, r.Version, r.CreatedBy, r.CreatedAt, r.UpdatedAt, s.synthetic)
		return err
	})
	if rerr, ok := refused(err); ok {
		return rerr
	}
	if err != nil {
		return fmt.Errorf("kitpg: insert: %w", err)
	}
	return nil
}

// Update implements recordkit.Store.
func (s *Store) Update(ctx context.Context, r recordkit.Row, e audit.Event, g *recordkit.Guard) error {
	if err := checkIDs(r.ID); err != nil {
		return recordkit.ErrNotFound
	}
	if r.RefID != "" && !ids.IsUUID(r.RefID) {
		return ErrBadID
	}
	err := s.write(ctx, r.TenantID, e, g, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, s.sql.update, r.TenantID, r.ID, r.RefType, nilIfEmpty(r.RefID), r.Status, nilIfEmpty(r.Day),
			nilIfEmpty(r.DayEnd), r.Qty, r.Sealed, r.Version, r.UpdatedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return recordkit.ErrConflict
		}
		return nil
	})
	if rerr, ok := refused(err); ok {
		return rerr
	}
	if errors.Is(err, recordkit.ErrConflict) {
		return recordkit.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("kitpg: update: %w", err)
	}
	return nil
}

// Get implements recordkit.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (recordkit.Row, error) {
	if err := checkIDs(id); err != nil {
		return recordkit.Row{}, recordkit.ErrNotFound
	}
	var r recordkit.Row
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scan(tx.QueryRow(ctx, s.sql.get, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return recordkit.Row{}, recordkit.ErrNotFound
	}
	if err != nil {
		return recordkit.Row{}, fmt.Errorf("kitpg: get: %w", err)
	}
	return r, nil
}

// List implements recordkit.Store.
func (s *Store) List(ctx context.Context, tenantID string, q recordkit.Query) ([]recordkit.Row, error) {
	for _, id := range []string{q.ParentID, q.RefID} {
		if id != "" && !ids.IsUUID(id) {
			return nil, ErrBadID
		}
	}
	var out []recordkit.Row
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		sql := s.sql.list
		if q.All {
			sql = s.sql.listAll
		}
		rows, err := tx.Query(ctx, sql, tenantID, q.Kind, nilIfEmpty(q.ParentID), q.RefType, nilIfEmpty(q.RefID))
		if err != nil {
			return err
		}
		out, err = collect(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("kitpg: list: %w", err)
	}
	return out, nil
}
