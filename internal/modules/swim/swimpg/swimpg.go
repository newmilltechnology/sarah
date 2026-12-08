// Package swimpg implements swim.Store on PostgreSQL, over the tables of
// migration 62001.
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the business, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. A write saves
// its pending audit record (audit_outbox) in the same transaction, and a
// versioned write only over the version it read: a stale one changes
// nothing and is swim.ErrConflict. Nothing is deleted.
package swimpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/swim"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("swimpg: id is not a uuid")

// Store is a swim.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ swim.Store = (*Store)(nil)

// New returns a Store over pool. synthetic is written on every row.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	progSQL   = `SELECT version, updated_by::text, updated_at FROM swim_programmes WHERE tenant_id = $1`
	levelsSQL = `SELECT id::text, name, ratio, active FROM swim_levels WHERE tenant_id = $1 ORDER BY position, id`
	skillsSQL = `SELECT id::text, level_id::text, name, active FROM swim_skills WHERE tenant_id = $1 ORDER BY position, id`

	progInsertSQL = `INSERT INTO swim_programmes (tenant_id, version, updated_by, updated_at, synthetic)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (tenant_id) DO NOTHING`
	progUpdateSQL = `UPDATE swim_programmes SET version = $2, updated_by = $3, updated_at = $4
		WHERE tenant_id = $1 AND version = $2 - 1`
	levelUpsertSQL = `INSERT INTO swim_levels (id, tenant_id, position, name, ratio, active, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET position = EXCLUDED.position, name = EXCLUDED.name, ratio = EXCLUDED.ratio,
			active = EXCLUDED.active WHERE swim_levels.tenant_id = EXCLUDED.tenant_id`
	skillUpsertSQL = `INSERT INTO swim_skills (id, tenant_id, level_id, position, name, active, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET position = EXCLUDED.position, name = EXCLUDED.name, active = EXCLUDED.active
			WHERE swim_skills.tenant_id = EXCLUDED.tenant_id AND swim_skills.level_id = EXCLUDED.level_id`

	swimmerSQL = `SELECT customer_id::text, level_id::text, guardians::text[], version, updated_by::text, updated_at
		FROM swim_swimmers WHERE tenant_id = $1 AND customer_id = $2`
	byGuardianSQL = `SELECT customer_id::text, level_id::text, guardians::text[], version, updated_by::text, updated_at
		FROM swim_swimmers WHERE tenant_id = $1 AND guardians @> ARRAY[$2::uuid] ORDER BY customer_id`
	swimmersSQL = `SELECT customer_id::text, level_id::text, guardians::text[], version, updated_by::text, updated_at
		FROM swim_swimmers WHERE tenant_id = $1 ORDER BY customer_id`
	swimmerInsertSQL = `INSERT INTO swim_swimmers (tenant_id, customer_id, level_id, guardians, version, updated_by, updated_at, synthetic)
		VALUES ($1, $2, $3, $4::text[]::uuid[], $5, $6, $7, $8) ON CONFLICT (tenant_id, customer_id) DO NOTHING`
	swimmerUpdateSQL = `UPDATE swim_swimmers SET level_id = $3, guardians = $4::text[]::uuid[], version = $5, updated_by = $6,
		updated_at = $7 WHERE tenant_id = $1 AND customer_id = $2 AND version = $5 - 1`

	markInsertSQL = `INSERT INTO swim_marks (id, tenant_id, customer_id, skill_id, mark, marked_by, marked_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	marksSQL = `SELECT id::text, customer_id::text, skill_id::text, mark, marked_by::text, marked_at
		FROM swim_marks WHERE tenant_id = $1 AND customer_id = $2 ORDER BY marked_at, id`
	moveInsertSQL = `INSERT INTO swim_moves (id, tenant_id, customer_id, kind, from_level, to_level, moved_by, moved_at, synthetic)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid, $6, $7, $8, $9)`
	movesSQL = `SELECT id::text, customer_id::text, kind, COALESCE(from_level::text, ''), to_level::text, moved_by::text, moved_at
		FROM swim_moves WHERE tenant_id = $1 AND customer_id = $2 ORDER BY moved_at, id`
)

func checkEvent(tenantID string, e audit.Event) error {
	if e.TenantID != tenantID {
		return errors.New("swimpg: audit event is for another business")
	}
	_, _, err := pgstore.CheckOutboxEvent(e)
	return err
}

// Programme implements swim.Store.
func (s *Store) Programme(ctx context.Context, tenantID string) (swim.Programme, bool, error) {
	if !ids.IsUUID(tenantID) {
		return swim.Programme{}, false, ErrBadID
	}
	p := swim.Programme{Levels: []swim.Level{}}
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var at time.Time
		err := tx.QueryRow(ctx, progSQL, tenantID).Scan(&p.Version, &p.UpdatedBy, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		at = at.UTC()
		p.UpdatedAt, found = &at, true
		rows, err := tx.Query(ctx, levelsSQL, tenantID)
		if err != nil {
			return err
		}
		at2 := map[string]int{}
		for rows.Next() {
			var l swim.Level
			if err := rows.Scan(&l.ID, &l.Name, &l.Ratio, &l.Active); err != nil {
				rows.Close()
				return err
			}
			l.Skills = []swim.Skill{}
			at2[l.ID] = len(p.Levels)
			p.Levels = append(p.Levels, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, skillsSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sk swim.Skill
			var level string
			if err := rows.Scan(&sk.ID, &level, &sk.Name, &sk.Active); err != nil {
				return err
			}
			if i, ok := at2[level]; ok {
				p.Levels[i].Skills = append(p.Levels[i].Skills, sk)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return swim.Programme{}, false, fmt.Errorf("swimpg: programme: %w", err)
	}
	return p, found, nil
}

// SaveProgramme implements swim.Store. Levels and skills are written by
// id in the order given; the service has already added back, inactive,
// anything the save left out.
func (s *Store) SaveProgramme(ctx context.Context, tenantID string, p swim.Programme, e audit.Event) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(p.UpdatedBy) || p.UpdatedAt == nil || p.Version < 1 {
		return ErrBadID
	}
	for _, l := range p.Levels {
		if !ids.IsUUID(l.ID) {
			return ErrBadID
		}
		for _, sk := range l.Skills {
			if !ids.IsUUID(sk.ID) {
				return ErrBadID
			}
		}
	}
	if err := checkEvent(tenantID, e); err != nil {
		return err
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, args := progUpdateSQL, []any{tenantID, p.Version, p.UpdatedBy, *p.UpdatedAt}
		if p.Version == 1 {
			q, args = progInsertSQL, append(args, s.synthetic)
		}
		tag, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return swim.ErrConflict
		}
		for i, l := range p.Levels {
			tag, err := tx.Exec(ctx, levelUpsertSQL, l.ID, tenantID, i, l.Name, l.Ratio, l.Active, s.synthetic)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return swim.ErrConflict // an id held by another business
			}
			for j, sk := range l.Skills {
				tag, err := tx.Exec(ctx, skillUpsertSQL, sk.ID, tenantID, l.ID, j, sk.Name, sk.Active, s.synthetic)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return swim.ErrConflict
				}
			}
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
	if err != nil {
		return fmt.Errorf("swimpg: save programme: %w", err)
	}
	return nil
}

func scanSwimmer(row pgx.Row) (swim.Swimmer, error) {
	var sw swim.Swimmer
	var at time.Time
	if err := row.Scan(&sw.CustomerID, &sw.LevelID, &sw.Guardians, &sw.Version, &sw.UpdatedBy, &at); err != nil {
		return swim.Swimmer{}, err
	}
	at = at.UTC()
	sw.UpdatedAt = &at
	if sw.Guardians == nil {
		sw.Guardians = []string{}
	}
	return sw, nil
}

// Swimmer implements swim.Store.
func (s *Store) Swimmer(ctx context.Context, tenantID, customerID string) (swim.Swimmer, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return swim.Swimmer{}, ErrBadID
	}
	var sw swim.Swimmer
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		sw, err = scanSwimmer(tx.QueryRow(ctx, swimmerSQL, tenantID, customerID))
		if errors.Is(err, pgx.ErrNoRows) {
			return swim.ErrNotFound
		}
		return err
	})
	if errors.Is(err, swim.ErrNotFound) {
		return swim.Swimmer{}, swim.ErrNotFound
	}
	if err != nil {
		return swim.Swimmer{}, fmt.Errorf("swimpg: swimmer: %w", err)
	}
	return sw, nil
}

// SaveSwimmer implements swim.Store.
func (s *Store) SaveSwimmer(ctx context.Context, tenantID string, sw swim.Swimmer, move *swim.Move, e audit.Event) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(sw.CustomerID) || !ids.IsUUID(sw.LevelID) || !ids.IsUUID(sw.UpdatedBy) ||
		sw.UpdatedAt == nil || sw.Version < 1 {
		return ErrBadID
	}
	for _, g := range sw.Guardians {
		if !ids.IsUUID(g) {
			return ErrBadID
		}
	}
	if move != nil && (!ids.IsUUID(move.ID) || move.CustomerID != sw.CustomerID || !ids.IsUUID(move.ToLevel) ||
		!ids.IsUUID(move.By) || (move.FromLevel != "" && !ids.IsUUID(move.FromLevel))) {
		return ErrBadID
	}
	if err := checkEvent(tenantID, e); err != nil {
		return err
	}
	guardians := sw.Guardians
	if guardians == nil {
		guardians = []string{}
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, args := swimmerUpdateSQL, []any{tenantID, sw.CustomerID, sw.LevelID, guardians, sw.Version, sw.UpdatedBy, *sw.UpdatedAt}
		if sw.Version == 1 {
			q, args = swimmerInsertSQL, append(args, s.synthetic)
		}
		tag, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return swim.ErrConflict
		}
		if move != nil {
			if _, err := tx.Exec(ctx, moveInsertSQL, move.ID, tenantID, move.CustomerID, move.Kind, move.FromLevel, move.ToLevel,
				move.By, move.At, s.synthetic); err != nil {
				return err
			}
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
	if err != nil {
		return fmt.Errorf("swimpg: save swimmer: %w", err)
	}
	return nil
}

// ByGuardian implements swim.Store.
func (s *Store) ByGuardian(ctx context.Context, tenantID, guardianID string) ([]swim.Swimmer, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(guardianID) {
		return nil, ErrBadID
	}
	out := []swim.Swimmer{}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, byGuardianSQL, tenantID, guardianID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sw, err := scanSwimmer(rows)
			if err != nil {
				return err
			}
			out = append(out, sw)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("swimpg: by guardian: %w", err)
	}
	return out, nil
}

// AddMark implements swim.Store.
func (s *Store) AddMark(ctx context.Context, tenantID string, m swim.Mark, e audit.Event) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(m.ID) || !ids.IsUUID(m.CustomerID) || !ids.IsUUID(m.SkillID) || !ids.IsUUID(m.By) {
		return ErrBadID
	}
	if err := checkEvent(tenantID, e); err != nil {
		return err
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, markInsertSQL, m.ID, tenantID, m.CustomerID, m.SkillID, m.Mark, m.By, m.At, s.synthetic); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
	if err != nil {
		return fmt.Errorf("swimpg: add mark: %w", err)
	}
	return nil
}

// Marks implements swim.Store.
func (s *Store) Marks(ctx context.Context, tenantID, customerID string) ([]swim.Mark, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return nil, ErrBadID
	}
	out := []swim.Mark{}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, marksSQL, tenantID, customerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m swim.Mark
			if err := rows.Scan(&m.ID, &m.CustomerID, &m.SkillID, &m.Mark, &m.By, &m.At); err != nil {
				return err
			}
			m.At = m.At.UTC()
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("swimpg: marks: %w", err)
	}
	return out, nil
}

// Moves implements swim.Store.
func (s *Store) Moves(ctx context.Context, tenantID, customerID string) ([]swim.Move, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return nil, ErrBadID
	}
	out := []swim.Move{}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, movesSQL, tenantID, customerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m swim.Move
			if err := rows.Scan(&m.ID, &m.CustomerID, &m.Kind, &m.FromLevel, &m.ToLevel, &m.By, &m.At); err != nil {
				return err
			}
			m.At = m.At.UTC()
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("swimpg: moves: %w", err)
	}
	return out, nil
}

// Swimmers implements swim.Store.
func (s *Store) Swimmers(ctx context.Context, tenantID string) ([]swim.Swimmer, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrBadID
	}
	out := []swim.Swimmer{}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, swimmersSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sw, err := scanSwimmer(rows)
			if err != nil {
				return err
			}
			out = append(out, sw)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("swimpg: swimmers: %w", err)
	}
	return out, nil
}
