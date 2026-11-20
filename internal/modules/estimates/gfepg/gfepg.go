// Package gfepg implements gfesvc.Store on PostgreSQL, over the gfe and
// gfe_line tables (migrations 5004 and 5006).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Nothing is
// deleted and an issued row is never edited: SaveIssued inserts the estimate
// as a draft with its lines and issues it in the same transaction (the
// migration's guard only lets lines join a draft), marks the estimate it
// replaces superseded, and saves the audit records (audit_outbox) with it.
package gfepg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/gfesvc"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("gfepg: id is not a uuid")

// Store is a gfesvc.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ gfesvc.Store = (*Store)(nil)

// New returns a Store over pool; synthetic is written on every row it saves.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	supersedeSQL = `UPDATE gfe SET status = 'superseded', updated_at = now()
		WHERE tenant_id = $1 AND id = $2 AND client_ref = $3 AND status = 'issued'`

	insertDraftSQL = `INSERT INTO gfe (id, tenant_id, client_ref, client_name, client_dob, primary_service, scheduled_on,
		recur_every, recur_count, recur_from, recur_to, diagnoses, status, due_by, supersedes_id, synthetic, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5::date, $6, $7::date, $8, $9, $10::date, $11::date, $12, 'draft', $13::date, $14, $15, $16, $16)`

	insertLineSQL = `INSERT INTO gfe_line (tenant_id, gfe_id, position, rendering_clinician_id, date_of_service, code,
		modifiers, label, units, charge_cents, place_of_service, diag_pointers, rendering_npi, synthetic)
		VALUES ($1, $2, $3, $4, $5::date, $6, $7, $8, $9, $10, $11, $12, $13, $14)`

	issueSQL = `UPDATE gfe SET status = 'issued', issued_at = $3, delivery = $4, doc_sha256 = $5, doc_html = $6, updated_at = $3
		WHERE tenant_id = $1 AND id = $2 AND status = 'draft'`

	gfeColumns = `id::text, tenant_id::text, client_ref::text, client_name, to_char(client_dob, 'YYYY-MM-DD'), primary_service,
		COALESCE(to_char(scheduled_on, 'YYYY-MM-DD'), ''), COALESCE(recur_every, ''), COALESCE(recur_count, 0),
		COALESCE(to_char(recur_from, 'YYYY-MM-DD'), ''), COALESCE(to_char(recur_to, 'YYYY-MM-DD'), ''), diagnoses, status,
		COALESCE(to_char(due_by, 'YYYY-MM-DD'), ''), issued_at, COALESCE(delivery, ''), COALESCE(supersedes_id::text, ''),
		COALESCE(doc_sha256, ''), synthetic, created_at, updated_at`

	getSQL = `SELECT ` + gfeColumns + ` FROM gfe WHERE tenant_id = $1 AND id = $2 AND status <> 'draft'`

	listSQL = `SELECT ` + gfeColumns + ` FROM gfe WHERE tenant_id = $1 AND client_ref = $2 AND status <> 'draft'
		ORDER BY issued_at DESC, id DESC`

	linesSQL = `SELECT gfe_id::text, COALESCE(rendering_clinician_id::text, ''), COALESCE(to_char(date_of_service, 'YYYY-MM-DD'), ''),
		code, modifiers, label, units, charge_cents, place_of_service, diag_pointers, COALESCE(rendering_npi, '')
		FROM gfe_line WHERE tenant_id = $1 AND gfe_id = ANY($2) ORDER BY gfe_id, position`

	pageSQL = `SELECT doc_html FROM gfe WHERE tenant_id = $1 AND id = $2 AND status <> 'draft'`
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

func dateArg(d *estapi.Date) any {
	if d == nil {
		return nil
	}
	return d.String()
}

func parseOpt(s string) (*estapi.Date, error) {
	if s == "" {
		return nil, nil
	}
	d, err := estapi.ParseDate(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// SaveIssued implements gfesvc.Store.
func (s *Store) SaveIssued(ctx context.Context, g estimates.GFE, page []byte, events []audit.Event) error {
	if err := checkIDs(g.TenantID, g.ID, g.ClientRef); err != nil {
		return err
	}
	if g.SupersedesID != "" {
		if err := checkIDs(g.SupersedesID); err != nil {
			return err
		}
	}
	if g.IssuedAt == nil || g.Status != estimates.Issued {
		return errors.New("gfepg: only an issued estimate is saved")
	}
	for _, e := range events {
		if e.TenantID != g.TenantID {
			return errors.New("gfepg: audit event is for another clinic")
		}
		if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
			return err
		}
	}
	var every, from, to any
	var count any
	if r := g.Recurring; r != nil {
		every, count, from, to = r.Every, r.Count, r.From.String(), r.To.String()
	}
	diagnoses := g.Diagnoses
	if diagnoses == nil {
		diagnoses = []string{}
	}
	at := g.IssuedAt.UTC()
	err := tenancy.WithTenant(ctx, s.pool, g.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if g.SupersedesID != "" {
			tag, err := tx.Exec(ctx, supersedeSQL, g.TenantID, g.SupersedesID, g.ClientRef)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return gfesvc.ErrNotSupersedable
			}
		}
		if _, err := tx.Exec(ctx, insertDraftSQL, g.ID, g.TenantID, g.ClientRef, g.ClientName, g.ClientDOB.String(),
			g.PrimaryService, dateArg(g.ScheduledOn), every, count, from, to, diagnoses, dateArg(g.DueBy),
			nilIfEmpty(g.SupersedesID), s.synthetic, at); err != nil {
			return err
		}
		for i, l := range g.Lines {
			mods := l.Line.Modifiers
			if mods == nil {
				mods = []string{}
			}
			ptrs := make([]int32, len(l.Line.DiagPointers))
			for j, p := range l.Line.DiagPointers {
				ptrs[j] = int32(p)
			}
			var dos any
			if !l.Line.DateOfService.IsZero() {
				dos = l.Line.DateOfService.String()
			}
			if _, err := tx.Exec(ctx, insertLineSQL, g.TenantID, g.ID, i+1, nilIfEmpty(l.RenderingClinicianID), dos,
				l.Line.Code, mods, l.Label, l.Line.Units, l.Line.ChargeCents, l.Line.PlaceOfService, ptrs,
				nilIfEmpty(l.Line.RenderingNPI), s.synthetic); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, issueSQL, g.TenantID, g.ID, at, nilIfEmpty(g.Delivery), g.DocSHA256, string(page))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("gfepg: estimate changed while issuing")
		}
		for _, e := range events {
			if err := pgstore.EnqueueTx(ctx, tx, e, ""); err != nil {
				return err
			}
		}
		return nil
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gfesvc.ErrNotSupersedable):
		return err
	default:
		return fmt.Errorf("gfepg: save issued estimate: %w", err)
	}
}

func scanGFE(row pgx.Row) (estimates.GFE, error) {
	var (
		g                                      estimates.GFE
		dob, sched, every, from, to, due, stat string
		count                                  int
	)
	if err := row.Scan(&g.ID, &g.TenantID, &g.ClientRef, &g.ClientName, &dob, &g.PrimaryService, &sched, &every, &count,
		&from, &to, &g.Diagnoses, &stat, &due, &g.IssuedAt, &g.Delivery, &g.SupersedesID, &g.DocSHA256, &g.Synthetic,
		&g.CreatedAt, &g.UpdatedAt); err != nil {
		return g, err
	}
	var err error
	if g.ClientDOB, err = estapi.ParseDate(dob); err != nil {
		return g, err
	}
	if g.ScheduledOn, err = parseOpt(sched); err != nil {
		return g, err
	}
	if g.DueBy, err = parseOpt(due); err != nil {
		return g, err
	}
	if every != "" {
		f, err1 := estapi.ParseDate(from)
		t, err2 := estapi.ParseDate(to)
		if err1 != nil || err2 != nil {
			return g, estapi.ErrBadDate
		}
		g.Recurring = &estimates.RecurringScope{Every: every, Count: count, From: f, To: t}
	}
	if len(g.Diagnoses) == 0 {
		g.Diagnoses = nil
	}
	g.Status = estimates.GFEStatus(stat)
	if g.IssuedAt != nil {
		u := g.IssuedAt.UTC()
		g.IssuedAt = &u
	}
	g.CreatedAt, g.UpdatedAt = g.CreatedAt.UTC(), g.UpdatedAt.UTC()
	return g, nil
}

// read loads estimates and their lines in one clinic transaction.
func (s *Store) read(ctx context.Context, tenantID, sql string, args ...any) ([]estimates.GFE, error) {
	var out []estimates.GFE
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		out = nil
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		index := map[string]int{}
		var idList []string
		for rows.Next() {
			g, err := scanGFE(rows)
			if err != nil {
				rows.Close()
				return err
			}
			index[g.ID] = len(out)
			idList = append(idList, g.ID)
			out = append(out, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(idList) == 0 {
			return nil
		}
		lines, err := tx.Query(ctx, linesSQL, tenantID, idList)
		if err != nil {
			return err
		}
		defer lines.Close()
		for lines.Next() {
			var (
				gfeID, dos string
				l          estimates.GFELine
				ptrs       []int32
			)
			if err := lines.Scan(&gfeID, &l.RenderingClinicianID, &dos, &l.Line.Code, &l.Line.Modifiers, &l.Label,
				&l.Line.Units, &l.Line.ChargeCents, &l.Line.PlaceOfService, &ptrs, &l.Line.RenderingNPI); err != nil {
				return err
			}
			if dos != "" {
				if l.Line.DateOfService, err = estapi.ParseDate(dos); err != nil {
					return err
				}
			}
			if len(l.Line.Modifiers) == 0 {
				l.Line.Modifiers = nil
			}
			for _, p := range ptrs {
				l.Line.DiagPointers = append(l.Line.DiagPointers, int(p))
			}
			i := index[gfeID]
			out[i].Lines = append(out[i].Lines, l)
		}
		return lines.Err()
	})
	return out, err
}

// Get implements gfesvc.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (estimates.GFE, error) {
	if err := checkIDs(tenantID, id); err != nil {
		return estimates.GFE{}, err
	}
	list, err := s.read(ctx, tenantID, getSQL, tenantID, id)
	if err != nil {
		return estimates.GFE{}, fmt.Errorf("gfepg: get estimate: %w", err)
	}
	if len(list) == 0 {
		return estimates.GFE{}, gfesvc.ErrNotFound
	}
	return list[0], nil
}

// ListForClient implements gfesvc.Store.
func (s *Store) ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.GFE, error) {
	if err := checkIDs(tenantID, clientRef); err != nil {
		return nil, err
	}
	list, err := s.read(ctx, tenantID, listSQL, tenantID, clientRef)
	if err != nil {
		return nil, fmt.Errorf("gfepg: list estimates: %w", err)
	}
	return list, nil
}

// Page implements gfesvc.Store.
func (s *Store) Page(ctx context.Context, tenantID, id string) ([]byte, error) {
	if err := checkIDs(tenantID, id); err != nil {
		return nil, err
	}
	var page *string
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, pageSQL, tenantID, id).Scan(&page)
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && page == nil) {
		return nil, gfesvc.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gfepg: read estimate page: %w", err)
	}
	return []byte(*page), nil
}
