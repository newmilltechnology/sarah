// Package claimspg implements claimstore.Store on PostgreSQL over the Claims
// module's tables (migrations 9001-9006).
//
// Every statement runs inside tenancy.WithTenant, so row level security scopes
// the transaction to the tenant, and every statement also binds tenant_id, so
// no query depends on row level security alone. A reference to another record
// (a payer, a claim) is checked inside the same tenant before it is written:
// a foreign key alone would accept another tenant's row, because PostgreSQL
// checks foreign keys without row level security.
//
// No value is formatted into SQL. A database failure is returned as a fixed
// message with its SQLSTATE code and never the driver's text, which can carry
// row values; a unique violation is claimstore.ErrConflict.
package claimspg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("claimspg: missing pool")

// Store is a claimstore.Store backed by PostgreSQL.
type Store struct {
	pool tenancy.Pool
	now  func() time.Time
}

var _ claimstore.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool, now: time.Now}, nil
}

type dbError struct {
	op   string
	code string
}

func (e dbError) Error() string {
	if e.code == "" {
		return "claimspg: " + e.op
	}
	return fmt.Sprintf("claimspg: %s (SQLSTATE %s)", e.op, e.code)
}

// fail maps a database error to a fixed error. It never wraps the original.
func fail(op string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) || errors.Is(err, claimstore.ErrConflict) ||
		errors.Is(err, claimstore.ErrNotFound) || errors.Is(err, claims.ErrInvalid) {
		return err
	}
	if _, ok := err.(dbError); ok {
		return err
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Code == "23505" {
			return claimstore.ErrConflict
		}
		return dbError{op: op, code: pg.Code}
	}
	return dbError{op: op}
}

func (s *Store) tx(ctx context.Context, tenantID, op string, fn func(context.Context, pgx.Tx) error) error {
	if err := tenancy.WithTenant(ctx, s.pool, tenantID, fn); err != nil {
		return fail(op, err)
	}
	return nil
}

func stamp(t time.Time, now func() time.Time) time.Time {
	if t.IsZero() {
		t = now()
	}
	return t.UTC()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func exists(ctx context.Context, tx pgx.Tx, sql string, args ...any) (bool, error) {
	var ok bool
	if err := tx.QueryRow(ctx, sql, args...).Scan(&ok); err != nil {
		return false, err
	}
	return ok, nil
}

const payerExistsSQL = `SELECT EXISTS (SELECT 1 FROM claim_payers WHERE tenant_id = $1 AND id = $2)`
const claimExistsSQL = `SELECT EXISTS (SELECT 1 FROM claims WHERE tenant_id = $1 AND id = $2)`

// PutPayer implements claimstore.Store.
func (s *Store) PutPayer(ctx context.Context, p claims.Payer) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, p.TenantID, "put payer", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE claim_payers SET name = $3, payer_id = $4, updated_at = now()
			WHERE tenant_id = $1 AND id = $2`, p.TenantID, p.ID, p.Name, p.PayerID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO claim_payers (id, tenant_id, name, payer_id, synthetic)
			VALUES ($1, $2, $3, $4, true)`, p.ID, p.TenantID, p.Name, p.PayerID)
		return err
	})
}

// GetPayer implements claimstore.Store.
func (s *Store) GetPayer(ctx context.Context, tenantID, payerRef string) (claims.Payer, bool, error) {
	var p claims.Payer
	found := false
	err := s.tx(ctx, tenantID, "get payer", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, name, payer_id, synthetic
			FROM claim_payers WHERE tenant_id = $1 AND id = $2`, tenantID, payerRef).
			Scan(&p.ID, &p.TenantID, &p.Name, &p.PayerID, &p.Synthetic)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	return p, found, err
}

// ListPayers implements claimstore.Store.
func (s *Store) ListPayers(ctx context.Context, tenantID string) ([]claims.Payer, error) {
	var out []claims.Payer
	err := s.tx(ctx, tenantID, "list payers", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, name, payer_id, synthetic
			FROM claim_payers WHERE tenant_id = $1 ORDER BY name, id`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p claims.Payer
			if err := rows.Scan(&p.ID, &p.TenantID, &p.Name, &p.PayerID, &p.Synthetic); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// PutCoverage implements claimstore.Store.
func (s *Store) PutCoverage(ctx context.Context, c claims.Coverage) error {
	if err := c.Validate(); err != nil {
		return err
	}
	var to any
	if c.EffectiveTo != nil {
		to = *c.EffectiveTo
	}
	args := append([]any{c.TenantID, c.ID, c.ClientRef, c.PayerRef, c.MemberID, string(c.Relationship),
		string(c.Priority), c.EffectiveFrom, to}, subscriberArgs(c.Subscriber)...)
	return s.tx(ctx, c.TenantID, "put coverage", func(ctx context.Context, tx pgx.Tx) error {
		ok, err := exists(ctx, tx, payerExistsSQL, c.TenantID, c.PayerRef)
		if err != nil {
			return err
		}
		if !ok {
			return claimstore.ErrNotFound
		}
		tag, err := tx.Exec(ctx, `UPDATE claim_coverages SET client_ref = $3, payer_ref = $4, member_id = $5,
			relationship = $6, priority = $7, effective_from = $8, effective_to = $9,
			subscriber_family = $10, subscriber_given = $11, subscriber_middle = $12, subscriber_suffix = $13,
			subscriber_dob = $14, subscriber_sex = $15, subscriber_line1 = $16, subscriber_line2 = $17,
			subscriber_city = $18, subscriber_state = $19, subscriber_zip = $20, updated_at = now()
			WHERE tenant_id = $1 AND id = $2`, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO claim_coverages (tenant_id, id, client_ref, payer_ref, member_id,
			relationship, priority, effective_from, effective_to, `+subscriberCols+`, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, true)`,
			args...)
		return err
	})
}

// subscriberCols are the coverage table's subscriber columns, in the order
// subscriberArgs gives their values and subscriberScan reads them.
const subscriberCols = `subscriber_family, subscriber_given, subscriber_middle, subscriber_suffix, subscriber_dob,
	subscriber_sex, subscriber_line1, subscriber_line2, subscriber_city, subscriber_state, subscriber_zip`

// subscriberArgs returns the eleven subscriber column values: all NULL when
// there is no subscriber, and NULL for an optional part left empty.
func subscriberArgs(s *claims.Subscriber) []any {
	if s == nil {
		return make([]any, 11)
	}
	var dob any
	if !s.DateOfBirth.IsZero() {
		dob = s.DateOfBirth
	}
	return []any{s.Family, s.Given, nullable(s.Middle), nullable(s.Suffix), dob,
		s.Sex, s.Address.Line1, nullable(s.Address.Line2), s.Address.City, s.Address.State, s.Address.Zip}
}

// subscriberScan holds one row's subscriber columns.
type subscriberScan struct {
	family, given, middle, suffix, sex, line1, line2, city, state, zip *string
	dob                                                                *time.Time
}

func (r *subscriberScan) dest() []any {
	return []any{&r.family, &r.given, &r.middle, &r.suffix, &r.dob,
		&r.sex, &r.line1, &r.line2, &r.city, &r.state, &r.zip}
}

// subscriber returns the block, or nil when the row has none (the table's
// CHECK keeps the required columns all set or all NULL).
func (r *subscriberScan) subscriber() *claims.Subscriber {
	if r.family == nil {
		return nil
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	s := &claims.Subscriber{Family: str(r.family), Given: str(r.given), Middle: str(r.middle), Suffix: str(r.suffix),
		Sex: str(r.sex), Address: claims.Address{Line1: str(r.line1), Line2: str(r.line2), City: str(r.city),
			State: str(r.state), Zip: str(r.zip)}}
	if r.dob != nil {
		s.DateOfBirth = claims.DateOf(*r.dob)
	}
	return s
}

// ListCoverage implements claimstore.Store.
func (s *Store) ListCoverage(ctx context.Context, tenantID, clientRef string) ([]claims.Coverage, error) {
	var out []claims.Coverage
	err := s.tx(ctx, tenantID, "list coverage", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, client_ref::text, payer_ref::text, member_id,
			relationship, priority, effective_from, effective_to, `+subscriberCols+`, synthetic, created_at, updated_at
			FROM claim_coverages WHERE tenant_id = $1 AND client_ref = $2
			ORDER BY effective_from, id`, tenantID, clientRef)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c claims.Coverage
			var rel, pri string
			var to *time.Time
			var sub subscriberScan
			dest := append([]any{&c.ID, &c.TenantID, &c.ClientRef, &c.PayerRef, &c.MemberID, &rel, &pri,
				&c.EffectiveFrom, &to}, sub.dest()...)
			dest = append(dest, &c.Synthetic, &c.CreatedAt, &c.UpdatedAt)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			c.Subscriber = sub.subscriber()
			c.Relationship, c.Priority = claims.Relationship(rel), claims.Priority(pri)
			c.EffectiveFrom = claims.DateOf(c.EffectiveFrom)
			if to != nil {
				d := claims.DateOf(*to)
				c.EffectiveTo = &d
			}
			c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

func pointers32(p []int) []int32 {
	out := make([]int32, len(p))
	for i, v := range p {
		out[i] = int32(v)
	}
	return out
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func writeLines(ctx context.Context, tx pgx.Tx, c claims.Claim) error {
	for i, l := range c.Lines {
		if _, err := tx.Exec(ctx, `INSERT INTO claim_lines (claim_id, line_number, tenant_id, service_date, code,
			modifiers, units, charge_cents, place_of_service, diag_pointers, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, true)`,
			c.ID, i+1, c.TenantID, l.ServiceDate, l.Code, orEmpty(l.Modifiers), l.Units, l.ChargeCents,
			l.PlaceOfService, pointers32(l.DiagPointers)); err != nil {
			return err
		}
	}
	return nil
}

// InsertClaim implements claimstore.Store.
func (s *Store) InsertClaim(ctx context.Context, c claims.Claim) error {
	if err := c.Validate(); err != nil {
		return err
	}
	created, updated := stamp(c.CreatedAt, s.now), stamp(c.UpdatedAt, s.now)
	return s.tx(ctx, c.TenantID, "insert claim", func(ctx context.Context, tx pgx.Tx) error {
		ok, err := exists(ctx, tx, payerExistsSQL, c.TenantID, c.PayerRef)
		if err != nil {
			return err
		}
		if !ok {
			return claimstore.ErrNotFound
		}
		if _, err := tx.Exec(ctx, `INSERT INTO claims (id, tenant_id, client_ref, control_number,
			rendering_npi, rendering_taxonomy, rendering_user_ref, billing_npi, billing_taxonomy,
			payer_ref, payer_id, member_id, relationship, diagnoses, frequency, original_ref, status,
			total_cents, synthetic, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, true, $19, $20)`,
			c.ID, c.TenantID, c.ClientRef, claims.PatientControlNumber(c.ID),
			c.Rendering.NPI, c.Rendering.Taxonomy, nullable(c.Rendering.UserRef), c.Billing.NPI, c.Billing.Taxonomy,
			c.PayerRef, c.PayerID, c.MemberID, string(c.Relationship), c.Diagnoses, string(c.Frequency),
			nullable(c.OriginalRef), string(c.Status), c.TotalCents, created, updated); err != nil {
			return err
		}
		return writeLines(ctx, tx, c)
	})
}

// UpdateDraft implements claimstore.Store.
func (s *Store) UpdateDraft(ctx context.Context, c claims.Claim) (bool, error) {
	if err := c.Validate(); err != nil {
		return false, err
	}
	if c.Status != claims.StatusDraft {
		return false, nil
	}
	updated := stamp(c.UpdatedAt, s.now)
	changed := false
	err := s.tx(ctx, c.TenantID, "update draft", func(ctx context.Context, tx pgx.Tx) error {
		ok, err := exists(ctx, tx, payerExistsSQL, c.TenantID, c.PayerRef)
		if err != nil {
			return err
		}
		if !ok {
			return claimstore.ErrNotFound
		}
		tag, err := tx.Exec(ctx, `UPDATE claims SET rendering_npi = $3, rendering_taxonomy = $4,
			rendering_user_ref = $5, billing_npi = $6, billing_taxonomy = $7, payer_ref = $8, payer_id = $9,
			member_id = $10, relationship = $11, diagnoses = $12, frequency = $13, original_ref = $14,
			total_cents = $15, updated_at = $16
			WHERE tenant_id = $1 AND id = $2 AND status = 'draft'`,
			c.TenantID, c.ID, c.Rendering.NPI, c.Rendering.Taxonomy, nullable(c.Rendering.UserRef),
			c.Billing.NPI, c.Billing.Taxonomy, c.PayerRef, c.PayerID, c.MemberID, string(c.Relationship),
			c.Diagnoses, string(c.Frequency), nullable(c.OriginalRef), c.TotalCents, updated)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM claim_lines WHERE tenant_id = $1 AND claim_id = $2`, c.TenantID, c.ID); err != nil {
			return err
		}
		if err := writeLines(ctx, tx, c); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

// SetStatus implements claimstore.Store.
func (s *Store) SetStatus(ctx context.Context, tenantID, claimID string, from, to claims.Status, at time.Time) (bool, error) {
	if !from.Valid() || !to.Valid() {
		return false, claims.ErrInvalid
	}
	changed := false
	err := s.tx(ctx, tenantID, "set status", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE claims SET status = $4, updated_at = $5
			WHERE tenant_id = $1 AND id = $2 AND status = $3`,
			tenantID, claimID, string(from), string(to), stamp(at, s.now))
		changed = err == nil && tag.RowsAffected() == 1
		return err
	})
	return changed, err
}

const claimColumns = `id::text, tenant_id::text, client_ref::text, rendering_npi, rendering_taxonomy,
	COALESCE(rendering_user_ref::text, ''), billing_npi, billing_taxonomy, payer_ref::text, payer_id, member_id,
	relationship, diagnoses, frequency, COALESCE(original_ref, ''), status, total_cents, synthetic,
	created_at, updated_at`

func scanClaim(row pgx.Row) (claims.Claim, error) {
	var c claims.Claim
	var rel, freq, status string
	err := row.Scan(&c.ID, &c.TenantID, &c.ClientRef, &c.Rendering.NPI, &c.Rendering.Taxonomy,
		&c.Rendering.UserRef, &c.Billing.NPI, &c.Billing.Taxonomy, &c.PayerRef, &c.PayerID, &c.MemberID,
		&rel, &c.Diagnoses, &freq, &c.OriginalRef, &status, &c.TotalCents, &c.Synthetic, &c.CreatedAt, &c.UpdatedAt)
	c.Relationship, c.Frequency, c.Status = claims.Relationship(rel), claims.Frequency(freq), claims.Status(status)
	c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
	return c, err
}

func loadLines(ctx context.Context, tx pgx.Tx, c *claims.Claim) error {
	rows, err := tx.Query(ctx, `SELECT service_date, code, modifiers, units, charge_cents, place_of_service,
		diag_pointers FROM claim_lines WHERE tenant_id = $1 AND claim_id = $2 ORDER BY line_number`,
		c.TenantID, c.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	c.Lines = nil
	for rows.Next() {
		var l claims.ServiceLine
		var ptr []int32
		if err := rows.Scan(&l.ServiceDate, &l.Code, &l.Modifiers, &l.Units, &l.ChargeCents,
			&l.PlaceOfService, &ptr); err != nil {
			return err
		}
		l.ServiceDate = claims.DateOf(l.ServiceDate)
		if len(l.Modifiers) == 0 {
			l.Modifiers = nil
		}
		for _, p := range ptr {
			l.DiagPointers = append(l.DiagPointers, int(p))
		}
		c.Lines = append(c.Lines, l)
	}
	return rows.Err()
}

func (s *Store) getOne(ctx context.Context, tenantID, op, where string, arg string) (claims.Claim, bool, error) {
	var c claims.Claim
	found := false
	err := s.tx(ctx, tenantID, op, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanClaim(tx.QueryRow(ctx, `SELECT `+claimColumns+` FROM claims WHERE tenant_id = $1 AND `+where, tenantID, arg))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return loadLines(ctx, tx, &c)
	})
	if !found {
		c = claims.Claim{}
	}
	return c, found, err
}

// GetClaim implements claimstore.Store.
func (s *Store) GetClaim(ctx context.Context, tenantID, claimID string) (claims.Claim, bool, error) {
	return s.getOne(ctx, tenantID, "get claim", "id = $2", claimID)
}

// ClaimByControlNumber implements claimstore.Store.
func (s *Store) ClaimByControlNumber(ctx context.Context, tenantID, controlNumber string) (claims.Claim, bool, error) {
	return s.getOne(ctx, tenantID, "get claim by control number", "control_number = $2", controlNumber)
}

// ListClaims implements claimstore.Store.
func (s *Store) ListClaims(ctx context.Context, tenantID, clientRef string) ([]claims.Claim, error) {
	var out []claims.Claim
	err := s.tx(ctx, tenantID, "list claims", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+claimColumns+` FROM claims WHERE tenant_id = $1 AND client_ref = $2
			ORDER BY created_at, id`, tenantID, clientRef)
		if err != nil {
			return err
		}
		for rows.Next() {
			c, err := scanClaim(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if err := loadLines(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// RecordSubmission implements claimstore.Store.
func (s *Store) RecordSubmission(ctx context.Context, tenantID, claimID, submissionID, setControl, provider string, at time.Time) error {
	return s.tx(ctx, tenantID, "record submission", func(ctx context.Context, tx pgx.Tx) error {
		ok, err := exists(ctx, tx, claimExistsSQL, tenantID, claimID)
		if err != nil {
			return err
		}
		if !ok {
			return claimstore.ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO claim_submissions (claim_id, submission_id, tenant_id, set_control,
			provider, submitted_at, synthetic) VALUES ($1, $2, $3, $4, $5, $6, true)`,
			claimID, submissionID, tenantID, setControl, provider, stamp(at, s.now))
		return err
	})
}

// ClaimBySubmission implements claimstore.Store.
func (s *Store) ClaimBySubmission(ctx context.Context, tenantID, submissionID, setControl string) (string, bool, error) {
	var id string
	found := false
	err := s.tx(ctx, tenantID, "claim by submission", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT claim_id::text FROM claim_submissions
			WHERE tenant_id = $1 AND submission_id = $2 AND set_control = $3`, tenantID, submissionID, setControl).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	return id, found, err
}

// adjustmentJSON and lineJSON are the stored JSON shapes of a remittance's
// adjustments and lines.
type adjustmentJSON struct {
	Group       string `json:"group"`
	Reason      string `json:"reason"`
	AmountCents int64  `json:"amount_cents"`
	Quantity    int    `json:"quantity"`
}

type lineJSON struct {
	LineNumber  int              `json:"line_number"`
	Code        string           `json:"code"`
	Modifiers   []string         `json:"modifiers"`
	ChargeCents int64            `json:"charge_cents"`
	PaidCents   int64            `json:"paid_cents"`
	Units       int              `json:"units"`
	Adjustments []adjustmentJSON `json:"adjustments"`
}

func toAdjJSON(a []claims.Adjustment) []adjustmentJSON {
	out := make([]adjustmentJSON, len(a))
	for i, x := range a {
		out[i] = adjustmentJSON{string(x.Group), x.Reason, x.AmountCents, x.Quantity}
	}
	return out
}

func fromAdjJSON(a []adjustmentJSON) []claims.Adjustment {
	if len(a) == 0 {
		return nil
	}
	out := make([]claims.Adjustment, len(a))
	for i, x := range a {
		out[i] = claims.Adjustment{Group: claims.GroupCode(x.Group), Reason: x.Reason, AmountCents: x.AmountCents, Quantity: x.Quantity}
	}
	return out
}

// InsertRemittance implements claimstore.Store.
func (s *Store) InsertRemittance(ctx context.Context, r claims.Remittance) error {
	if err := claimstore.ValidateRemittance(r); err != nil {
		return err
	}
	lines := make([]lineJSON, len(r.Lines))
	for i, l := range r.Lines {
		lines[i] = lineJSON{l.LineNumber, l.Code, orEmpty(l.Modifiers), l.ChargeCents, l.PaidCents, l.Units, toAdjJSON(l.Adjustments)}
	}
	adj, err := json.Marshal(toAdjJSON(r.Adjustments))
	if err != nil {
		return dbError{op: "encode remittance"}
	}
	ln, err := json.Marshal(lines)
	if err != nil {
		return dbError{op: "encode remittance"}
	}
	return s.tx(ctx, r.TenantID, "insert remittance", func(ctx context.Context, tx pgx.Tx) error {
		ok, err := exists(ctx, tx, claimExistsSQL, r.TenantID, r.ClaimRef)
		if err != nil {
			return err
		}
		if !ok {
			return claimstore.ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO claim_remittances (id, tenant_id, claim_id, payer_claim_control_number,
			status_code, charge_cents, paid_cents, patient_resp_cents, adjustments, lines, received_at, synthetic)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11, true)`,
			r.ID, r.TenantID, r.ClaimRef, r.PayerClaimControlNumber, r.StatusCode, r.ChargeCents, r.PaidCents,
			r.PatientRespCents, string(adj), string(ln), r.ReceivedAt.UTC())
		return err
	})
}

// ListRemittances implements claimstore.Store.
func (s *Store) ListRemittances(ctx context.Context, tenantID, claimID string) ([]claims.Remittance, error) {
	var out []claims.Remittance
	err := s.tx(ctx, tenantID, "list remittances", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, claim_id::text, payer_claim_control_number,
			status_code, charge_cents, paid_cents, patient_resp_cents, adjustments::text, lines::text, received_at,
			synthetic FROM claim_remittances WHERE tenant_id = $1 AND claim_id = $2 ORDER BY received_at, id`,
			tenantID, claimID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r claims.Remittance
			var adj, ln string
			if err := rows.Scan(&r.ID, &r.TenantID, &r.ClaimRef, &r.PayerClaimControlNumber, &r.StatusCode,
				&r.ChargeCents, &r.PaidCents, &r.PatientRespCents, &adj, &ln, &r.ReceivedAt, &r.Synthetic); err != nil {
				return err
			}
			var a []adjustmentJSON
			var lines []lineJSON
			if json.Unmarshal([]byte(adj), &a) != nil || json.Unmarshal([]byte(ln), &lines) != nil {
				return dbError{op: "decode remittance"}
			}
			r.Adjustments = fromAdjJSON(a)
			for _, l := range lines {
				mods := l.Modifiers
				if len(mods) == 0 {
					mods = nil
				}
				r.Lines = append(r.Lines, claims.LinePayment{LineNumber: l.LineNumber, Code: l.Code, Modifiers: mods,
					ChargeCents: l.ChargeCents, PaidCents: l.PaidCents, Units: l.Units, Adjustments: fromAdjJSON(l.Adjustments)})
			}
			r.ReceivedAt = r.ReceivedAt.UTC()
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
