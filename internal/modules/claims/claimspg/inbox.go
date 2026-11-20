package claimspg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimstore"
)

// InboxCursor implements claimstore.Inbox.
func (s *Store) InboxCursor(ctx context.Context, tenantID, provider string) (time.Time, bool, error) {
	var at time.Time
	found := false
	err := s.tx(ctx, tenantID, "inbox cursor", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT cursor_at FROM claim_inbox_cursors WHERE tenant_id = $1 AND provider = $2`,
			tenantID, provider).Scan(&at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	return at.UTC(), found, err
}

// InboxAdd implements claimstore.Inbox.
func (s *Store) InboxAdd(ctx context.Context, tenantID, provider string, files []claimstore.InboxFile, cursor time.Time) (int, error) {
	if !claimstore.ValidInboxProvider(provider) || cursor.IsZero() {
		return 0, claims.ErrInvalid
	}
	for _, f := range files {
		if err := claimstore.ValidateInboxFile(f); err != nil {
			return 0, err
		}
	}
	added := 0
	err := s.tx(ctx, tenantID, "inbox add", func(ctx context.Context, tx pgx.Tx) error {
		now := s.now().UTC()
		for _, f := range files {
			tag, err := tx.Exec(ctx, `INSERT INTO claim_inbox (tenant_id, provider, external_id, kind, data,
				received_at, added_at, synthetic) VALUES ($1, $2, $3, $4, $5, $6, $7, true)
				ON CONFLICT (tenant_id, provider, external_id) DO NOTHING`,
				tenantID, provider, f.ExternalID, f.Kind, f.Data, f.ReceivedAt.UTC(), now)
			if err != nil {
				return err
			}
			added += int(tag.RowsAffected())
		}
		_, err := tx.Exec(ctx, `INSERT INTO claim_inbox_cursors (tenant_id, provider, cursor_at, updated_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (tenant_id, provider) DO UPDATE
			SET cursor_at = GREATEST(claim_inbox_cursors.cursor_at, EXCLUDED.cursor_at), updated_at = EXCLUDED.updated_at`,
			tenantID, provider, cursor.UTC(), now)
		return err
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

// InboxTake implements claimstore.Inbox.
func (s *Store) InboxTake(ctx context.Context, tenantID, provider string, kinds []string, at time.Time) ([]claimstore.InboxFile, error) {
	var out []claimstore.InboxFile
	err := s.tx(ctx, tenantID, "inbox take", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE claim_inbox SET delivered_at = $4
			WHERE tenant_id = $1 AND provider = $2 AND delivered_at IS NULL AND kind = ANY($3)
			RETURNING external_id, kind, data, received_at, synthetic`,
			tenantID, provider, kinds, stamp(at, s.now))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f claimstore.InboxFile
			if err := rows.Scan(&f.ExternalID, &f.Kind, &f.Data, &f.ReceivedAt, &f.Synthetic); err != nil {
				return err
			}
			f.ReceivedAt = f.ReceivedAt.UTC()
			out = append(out, f)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	claimstore.SortInbox(out)
	return out, nil
}
