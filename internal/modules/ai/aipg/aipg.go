// Package aipg implements ai.Store on PostgreSQL, over the ai_requests and
// ai_outputs tables (migrations 20001 and 20002).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the tenant, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Sealed outputs
// arrive sealed and leave sealed: this package never sees content.
package aipg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is malformed.
var ErrBadID = errors.New("aipg: bad id")

// ErrStore is returned for a database failure; it carries no detail.
var ErrStore = errors.New("aipg: store failed")

// Store is an ai.Store backed by PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ ai.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

func uuids(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func (s *Store) tx(ctx context.Context, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if err := uuids(tenantID); err != nil {
		return err
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, fn)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ai.ErrStoreNotFound), errors.Is(err, ai.ErrStoreConflict), errors.Is(err, ErrBadID):
		return err
	default:
		return ErrStore
	}
}

const (
	reqCols = `id::text, tenant_id::text, action_id, actor_id::text, subject_type, subject_id, status, code, backend,
		model_id, model_sha256, input_sha256, output_sha256, tokens_in, tokens_out, created_at, started_at, finished_at,
		decided_at, decision, synthetic`

	insertSQL = `INSERT INTO ai_requests (id, tenant_id, action_id, actor_id, subject_type, subject_id, status,
		input_sha256, created_at, synthetic) VALUES ($1, $2, $3, $4, $5, $6, 'queued', $7, $8, $9)`

	getSQL = `SELECT ` + reqCols + ` FROM ai_requests WHERE tenant_id = $1 AND id = $2`

	countSQL = `SELECT count(*) FROM ai_requests WHERE tenant_id = $1 AND ($2 = '' OR actor_id::text = $2) AND created_at >= $3`

	pendingSQL = `SELECT count(*) FROM ai_requests WHERE tenant_id = $1 AND status IN ('queued', 'running')`

	startSQL = `UPDATE ai_requests SET status = 'running', started_at = $3 WHERE tenant_id = $1 AND id = $2 AND status = 'queued'`

	finishSQL = `UPDATE ai_requests SET status = $3, code = $4, backend = $5, model_id = $6, model_sha256 = $7,
		output_sha256 = $8, tokens_in = $9, tokens_out = $10, finished_at = $11
		WHERE tenant_id = $1 AND id = $2 AND status = 'running'`

	insertOutSQL = `INSERT INTO ai_outputs (tenant_id, request_id, output_enc, expires_at) VALUES ($1, $2, $3, $4)`

	outSQL = `SELECT tenant_id::text, request_id::text, output_enc, expires_at FROM ai_outputs WHERE tenant_id = $1 AND request_id = $2`

	decideSQL = `UPDATE ai_requests SET status = $3, decision = $3, decided_at = $4
		WHERE tenant_id = $1 AND id = $2 AND status = 'ready'`

	expireSQL = `UPDATE ai_requests r SET status = 'expired' FROM ai_outputs o
		WHERE r.tenant_id = $1 AND o.tenant_id = $1 AND o.request_id = r.id AND r.status = 'ready' AND o.expires_at <= $2`

	staleSQL = `UPDATE ai_requests SET status = 'failed', code = 'timeout', finished_at = $2
		WHERE tenant_id = $1 AND status IN ('queued', 'running') AND created_at < $3`

	blankSQL = `UPDATE ai_outputs o SET output_enc = ''::bytea FROM ai_requests r
		WHERE o.tenant_id = $1 AND r.tenant_id = $1 AND r.id = o.request_id AND octet_length(o.output_enc) > 0
		AND (o.expires_at <= $2 OR r.decided_at IS NOT NULL)`
)

// Insert implements ai.Store.
func (s *Store) Insert(ctx context.Context, r ai.RequestRow) error {
	if err := uuids(r.ID, r.TenantID, r.ActorID); err != nil {
		return err
	}
	if r.Status != ai.StatusQueued {
		return ai.ErrStoreConflict
	}
	return s.tx(ctx, r.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertSQL, r.ID, r.TenantID, r.ActionID, r.ActorID, r.SubjectType, r.SubjectID,
			r.InputSHA256, r.CreatedAt.UTC(), r.Synthetic)
		return err
	})
}

func scanReq(row pgx.Row) (ai.RequestRow, error) {
	var r ai.RequestRow
	err := row.Scan(&r.ID, &r.TenantID, &r.ActionID, &r.ActorID, &r.SubjectType, &r.SubjectID, &r.Status, &r.Code,
		&r.Backend, &r.ModelID, &r.ModelSHA256, &r.InputSHA256, &r.OutputSHA256, &r.TokensIn, &r.TokensOut,
		&r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.DecidedAt, &r.Decision, &r.Synthetic)
	return r, err
}

// Get implements ai.Store.
func (s *Store) Get(ctx context.Context, tenantID, id string) (ai.RequestRow, error) {
	if err := uuids(tenantID, id); err != nil {
		return ai.RequestRow{}, err
	}
	var out ai.RequestRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		r, err := scanReq(tx.QueryRow(ctx, getSQL, tenantID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ai.ErrStoreNotFound
		}
		out = r
		return err
	})
	return out, err
}

// CountSince implements ai.Store.
func (s *Store) CountSince(ctx context.Context, tenantID, actorID string, since time.Time) (int, error) {
	if actorID != "" {
		if err := uuids(actorID); err != nil {
			return 0, err
		}
	}
	var n int
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, countSQL, tenantID, actorID, since.UTC()).Scan(&n)
	})
	return n, err
}

// CountPending implements ai.Store.
func (s *Store) CountPending(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, pendingSQL, tenantID).Scan(&n)
	})
	return n, err
}

// exists tells a missing row from one in the wrong state.
func exists(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM ai_requests WHERE tenant_id = $1 AND id = $2`, tenantID, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ai.ErrStoreNotFound
	}
	if err != nil {
		return err
	}
	return ai.ErrStoreConflict
}

// Start implements ai.Store.
func (s *Store) Start(ctx context.Context, tenantID, id string, at time.Time) error {
	if err := uuids(tenantID, id); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, startSQL, tenantID, id, at.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return exists(ctx, tx, tenantID, id)
		}
		return nil
	})
}

// Finish implements ai.Store.
func (s *Store) Finish(ctx context.Context, tenantID, id string, f ai.Finish) error {
	if err := uuids(tenantID, id); err != nil {
		return err
	}
	if (f.Status != ai.StatusReady && f.Status != ai.StatusFailed) || (f.Status == ai.StatusReady) != (f.Output != nil) {
		return ai.ErrStoreConflict
	}
	if f.Output != nil && (f.Output.TenantID != tenantID || f.Output.RequestID != id || len(f.Output.OutputEnc) < 29) {
		return ai.ErrStoreConflict
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, finishSQL, tenantID, id, f.Status, f.Code, f.Backend, f.ModelID, f.ModelSHA256,
			f.OutputSHA256, f.TokensIn, f.TokensOut, f.At.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return exists(ctx, tx, tenantID, id)
		}
		if f.Output != nil {
			if _, err := tx.Exec(ctx, insertOutSQL, tenantID, id, f.Output.OutputEnc, f.Output.ExpiresAt.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

// Output implements ai.Store.
func (s *Store) Output(ctx context.Context, tenantID, id string) (ai.OutputRow, error) {
	if err := uuids(tenantID, id); err != nil {
		return ai.OutputRow{}, err
	}
	var out ai.OutputRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, outSQL, tenantID, id).Scan(&out.TenantID, &out.RequestID, &out.OutputEnc, &out.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ai.ErrStoreNotFound
		}
		return err
	})
	if out.OutputEnc == nil {
		out.OutputEnc = []byte{}
	}
	return out, err
}

// Decide implements ai.Store.
func (s *Store) Decide(ctx context.Context, tenantID, id, decision string, at time.Time) error {
	if err := uuids(tenantID, id); err != nil {
		return err
	}
	switch decision {
	case ai.DecisionUsed, ai.DecisionEdited, ai.DecisionDiscarded:
	default:
		return ai.ErrStoreConflict
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, decideSQL, tenantID, id, decision, at.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return exists(ctx, tx, tenantID, id)
		}
		return nil
	})
}

// Purge implements ai.Store.
func (s *Store) Purge(ctx context.Context, tenantID string, now, stale time.Time) (int, error) {
	var n int
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, expireSQL, tenantID, now.UTC()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, staleSQL, tenantID, now.UTC(), stale.UTC()); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, blankSQL, tenantID, now.UTC())
		if err != nil {
			return err
		}
		n = int(tag.RowsAffected())
		return nil
	})
	return n, err
}
