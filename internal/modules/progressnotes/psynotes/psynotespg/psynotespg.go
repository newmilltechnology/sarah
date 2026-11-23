// Package psynotespg implements psynotes.Store on PostgreSQL, over the
// psychotherapy_notes table (Progress Notes migration 19001).
//
// Each note's text is sealed with its own random data key, and the data key
// with the clinic's field key (psynotes.SealNote), both bound to the note's
// clinic, client, author and id. Every method checks its input before any
// query, runs inside tenancy.WithTenant, filters by tenant_id as well as row
// level security and, for reads, by author_user_id: only the author's own
// notes are ever read. Values pass only as bind parameters. Nothing updates
// or deletes a note; the app role has no grant to.
package psynotespg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/progressnotes/psynotes"
	"newmill-platform/internal/tenancy"
)

// Store is a psynotes.Store backed by psychotherapy_notes.
type Store struct {
	pool tenancy.Pool
	kek  []byte
}

var _ psynotes.Store = (*Store)(nil)

// New returns a Store over pool that seals each note's data key with kek,
// the field key (32 bytes).
func New(pool tenancy.Pool, kek []byte) (*Store, error) {
	if pool == nil || len(kek) != 32 {
		return nil, errors.New("psynotespg: a pool and a 32-byte field key are required")
	}
	return &Store{pool: pool, kek: append([]byte(nil), kek...)}, nil
}

const (
	amendsSQL = `SELECT EXISTS (SELECT 1 FROM psychotherapy_notes
		WHERE tenant_id = $1 AND client_id = $2 AND author_user_id = $3 AND id = $4)`

	insertSQL = `INSERT INTO psychotherapy_notes
		(id, tenant_id, client_id, author_user_id, kind, amends_note_id, appointment_id, session_date,
		 dek_enc, body_enc, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`

	listSQL = `SELECT id::text, kind, amends_note_id::text, appointment_id::text, session_date,
		dek_enc, body_enc, created_at, synthetic
		FROM psychotherapy_notes
		WHERE tenant_id = $1 AND client_id = $2 AND author_user_id = $3
		ORDER BY created_at, id`
)

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Insert implements psynotes.Store.
func (s *Store) Insert(ctx context.Context, n psynotes.Note) error {
	n, err := psynotes.Check(n)
	if err != nil {
		return err
	}
	sealed, err := psynotes.SealNote(s.kek, n)
	if err != nil {
		return errors.New("psynotespg: seal note")
	}
	err = tenancy.WithTenant(ctx, s.pool, n.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if n.Kind == psynotes.KindAddendum {
			var ok bool
			if err := tx.QueryRow(ctx, amendsSQL, n.TenantID, n.ClientID, n.AuthorUserID, n.AmendsNoteID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return psynotes.ErrNotFound
			}
		}
		_, err := tx.Exec(ctx, insertSQL, n.ID, n.TenantID, n.ClientID, n.AuthorUserID, n.Kind, orNil(n.AmendsNoteID),
			orNil(n.AppointmentID), n.SessionDate, sealed.DEK, sealed.Body, n.CreatedAt, n.Synthetic)
		return err
	})
	var pgErr *pgconn.PgError
	switch {
	case err == nil, errors.Is(err, psynotes.ErrNotFound):
		return err
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return psynotes.ErrDuplicate
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		// The client or author is not in this clinic.
		return psynotes.ErrNotFound
	default:
		return fmt.Errorf("psynotespg: insert note: %w", err)
	}
}

// ListForAuthor implements psynotes.Store. A note that does not open is an
// error: no note is returned half-read.
func (s *Store) ListForAuthor(ctx context.Context, tenantID, clientID, authorUserID string) ([]psynotes.Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(authorUserID) {
		return nil, psynotes.ErrInvalid
	}
	var out []psynotes.Note
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listSQL, tenantID, clientID, authorUserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			n := psynotes.Note{TenantID: tenantID, ClientID: clientID, AuthorUserID: authorUserID}
			var (
				amends, appt *string
				day          time.Time
				sealed       psynotes.Sealed
			)
			if err := rows.Scan(&n.ID, &n.Kind, &amends, &appt, &day, &sealed.DEK, &sealed.Body, &n.CreatedAt, &n.Synthetic); err != nil {
				return err
			}
			body, err := psynotes.OpenNote(s.kek, n, sealed)
			if err != nil {
				return errors.New("psynotespg: a note did not open")
			}
			n.Body = body
			if amends != nil {
				n.AmendsNoteID = *amends
			}
			if appt != nil {
				n.AppointmentID = *appt
			}
			y, m, d := day.Date()
			n.SessionDate = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			n.CreatedAt = n.CreatedAt.UTC()
			out = append(out, n)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("psynotespg: list notes: %w", err)
	}
	return out, nil
}
