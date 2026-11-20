// Package sbpg implements sbsvc.Store on PostgreSQL, over the superbill and
// superbill_line tables (migrations 5005 and 5006).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. A superbill is
// written once, with its lines, page and audit records (audit_outbox), in
// one transaction; the tables grant no UPDATE or DELETE.
package sbpg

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
	"newmill-platform/internal/modules/estimates/sbsvc"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("sbpg: id is not a uuid")

// Store is an sbsvc.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ sbsvc.Store = (*Store)(nil)

// New returns a Store over pool; synthetic is written on every row it saves.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	insertSQL = `INSERT INTO superbill (id, tenant_id, client_ref, client_name, client_dob, client_address, period_from,
		period_to, diagnoses, issued_at, doc_sha256, doc_html, synthetic, created_at)
		VALUES ($1, $2, $3, $4, $5::date, $6, $7::date, $8::date, $9, $10, $11, $12, $13, $10)`

	insertLineSQL = `INSERT INTO superbill_line (tenant_id, superbill_id, position, appointment_ref, date_of_service, code,
		modifiers, label, units, charge_cents, place_of_service, diag_pointers, rendering_npi, paid_cents, synthetic)
		VALUES ($1, $2, $3, $4, $5::date, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`

	columns = `id::text, tenant_id::text, client_ref::text, client_name, to_char(client_dob, 'YYYY-MM-DD'), client_address,
		to_char(period_from, 'YYYY-MM-DD'), to_char(period_to, 'YYYY-MM-DD'), diagnoses, issued_at, doc_sha256, synthetic,
		created_at`

	getSQL = `SELECT ` + columns + ` FROM superbill WHERE tenant_id = $1 AND id = $2`

	listSQL = `SELECT ` + columns + ` FROM superbill WHERE tenant_id = $1 AND client_ref = $2 ORDER BY issued_at DESC, id DESC`

	linesSQL = `SELECT superbill_id::text, COALESCE(appointment_ref::text, ''), to_char(date_of_service, 'YYYY-MM-DD'), code,
		modifiers, label, units, charge_cents, place_of_service, diag_pointers, COALESCE(rendering_npi, ''), paid_cents
		FROM superbill_line WHERE tenant_id = $1 AND superbill_id = ANY($2) ORDER BY superbill_id, position`

	pageSQL = `SELECT doc_html FROM superbill WHERE tenant_id = $1 AND id = $2`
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

// Save implements sbsvc.Store.
func (s *Store) Save(ctx context.Context, sb estimates.Superbill, page []byte, events []audit.Event) error {
	if err := checkIDs(sb.TenantID, sb.ID, sb.ClientRef); err != nil {
		return err
	}
	for _, l := range sb.Lines {
		if l.AppointmentRef != "" {
			if err := checkIDs(l.AppointmentRef); err != nil {
				return err
			}
		}
	}
	if sb.IssuedAt == nil {
		return errors.New("sbpg: only an issued superbill is saved")
	}
	for _, e := range events {
		if e.TenantID != sb.TenantID {
			return errors.New("sbpg: audit event is for another clinic")
		}
		if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
			return err
		}
	}
	diagnoses := sb.Diagnoses
	if diagnoses == nil {
		diagnoses = []string{}
	}
	err := tenancy.WithTenant(ctx, s.pool, sb.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertSQL, sb.ID, sb.TenantID, sb.ClientRef, sb.ClientName, sb.ClientDOB.String(),
			sb.ClientAddress, sb.PeriodFrom.String(), sb.PeriodTo.String(), diagnoses, sb.IssuedAt.UTC(), sb.DocSHA256,
			string(page), s.synthetic); err != nil {
			return err
		}
		for i, l := range sb.Lines {
			mods := l.Line.Modifiers
			if mods == nil {
				mods = []string{}
			}
			ptrs := make([]int32, len(l.Line.DiagPointers))
			for j, p := range l.Line.DiagPointers {
				ptrs[j] = int32(p)
			}
			if _, err := tx.Exec(ctx, insertLineSQL, sb.TenantID, sb.ID, i+1, nilIfEmpty(l.AppointmentRef),
				l.Line.DateOfService.String(), l.Line.Code, mods, l.Label, l.Line.Units, l.Line.ChargeCents,
				l.Line.PlaceOfService, ptrs, nilIfEmpty(l.Line.RenderingNPI), l.PaidCents, s.synthetic); err != nil {
				return err
			}
		}
		for _, e := range events {
			if err := pgstore.EnqueueTx(ctx, tx, e, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sbpg: save superbill: %w", err)
	}
	return nil
}

func scanBill(row pgx.Row) (estimates.Superbill, error) {
	var (
		sb            estimates.Superbill
		dob, from, to string
	)
	if err := row.Scan(&sb.ID, &sb.TenantID, &sb.ClientRef, &sb.ClientName, &dob, &sb.ClientAddress, &from, &to,
		&sb.Diagnoses, &sb.IssuedAt, &sb.DocSHA256, &sb.Synthetic, &sb.CreatedAt); err != nil {
		return sb, err
	}
	var err error
	if sb.ClientDOB, err = estapi.ParseDate(dob); err != nil {
		return sb, err
	}
	if sb.PeriodFrom, err = estapi.ParseDate(from); err != nil {
		return sb, err
	}
	if sb.PeriodTo, err = estapi.ParseDate(to); err != nil {
		return sb, err
	}
	if len(sb.Diagnoses) == 0 {
		sb.Diagnoses = nil
	}
	if sb.IssuedAt != nil {
		u := sb.IssuedAt.UTC()
		sb.IssuedAt = &u
	}
	sb.CreatedAt = sb.CreatedAt.UTC()
	return sb, nil
}

func (s *Store) read(ctx context.Context, tenantID, sql string, args ...any) ([]estimates.Superbill, error) {
	var out []estimates.Superbill
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		out = nil
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		index := map[string]int{}
		var idList []string
		for rows.Next() {
			sb, err := scanBill(rows)
			if err != nil {
				rows.Close()
				return err
			}
			index[sb.ID] = len(out)
			idList = append(idList, sb.ID)
			out = append(out, sb)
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
				billID, dos string
				l           estimates.SuperbillLine
				ptrs        []int32
			)
			if err := lines.Scan(&billID, &l.AppointmentRef, &dos, &l.Line.Code, &l.Line.Modifiers, &l.Label, &l.Line.Units,
				&l.Line.ChargeCents, &l.Line.PlaceOfService, &ptrs, &l.Line.RenderingNPI, &l.PaidCents); err != nil {
				return err
			}
			if l.Line.DateOfService, err = estapi.ParseDate(dos); err != nil {
				return err
			}
			if len(l.Line.Modifiers) == 0 {
				l.Line.Modifiers = nil
			}
			for _, p := range ptrs {
				l.Line.DiagPointers = append(l.Line.DiagPointers, int(p))
			}
			i := index[billID]
			out[i].Lines = append(out[i].Lines, l)
		}
		return lines.Err()
	})
	return out, err
}

// Get implements sbsvc.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (estimates.Superbill, error) {
	if err := checkIDs(tenantID, id); err != nil {
		return estimates.Superbill{}, err
	}
	list, err := s.read(ctx, tenantID, getSQL, tenantID, id)
	if err != nil {
		return estimates.Superbill{}, fmt.Errorf("sbpg: get superbill: %w", err)
	}
	if len(list) == 0 {
		return estimates.Superbill{}, sbsvc.ErrNotFound
	}
	return list[0], nil
}

// ListForClient implements sbsvc.Store.
func (s *Store) ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.Superbill, error) {
	if err := checkIDs(tenantID, clientRef); err != nil {
		return nil, err
	}
	list, err := s.read(ctx, tenantID, listSQL, tenantID, clientRef)
	if err != nil {
		return nil, fmt.Errorf("sbpg: list superbills: %w", err)
	}
	return list, nil
}

// Page implements sbsvc.Store.
func (s *Store) Page(ctx context.Context, tenantID, id string) ([]byte, error) {
	if err := checkIDs(tenantID, id); err != nil {
		return nil, err
	}
	var page string
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, pageSQL, tenantID, id).Scan(&page)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sbsvc.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sbpg: read superbill page: %w", err)
	}
	return []byte(page), nil
}
