// Package notespg implements notes.Store on PostgreSQL, over the
// client_notes table (Client Record module migration 1004).
//
// A note's text is sealed with the field key before it leaves the process
// and opened after it is read (internal/fieldcrypt, AES-GCM), bound to its
// clinic, client and note id, so a sealed text moved to another row does not
// open. Every method checks its input before any query, runs inside
// tenancy.WithTenant, filters by tenant_id as well as row level security,
// and passes values only as bind parameters. Nothing updates or deletes a
// note.
package notespg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/tenancy"
)

// Store is a notes.Store backed by client_notes.
type Store struct {
	pool tenancy.Pool
	key  []byte
}

var _ notes.Store = (*Store)(nil)

// New returns a Store over pool that seals note text with key, the field
// key (32 bytes).
func New(pool tenancy.Pool, key []byte) (*Store, error) {
	if pool == nil || len(key) != 32 {
		return nil, errors.New("notespg: a pool and a 32-byte field key are required")
	}
	return &Store{pool: pool, key: append([]byte(nil), key...)}, nil
}

// BodyAAD binds a sealed note text to its clinic, client and note.
func BodyAAD(tenantID, clientID, noteID string) []byte {
	return []byte("client_notes.body_enc:" + tenantID + ":" + clientID + ":" + noteID)
}

const (
	amendsSQL = `SELECT EXISTS (SELECT 1 FROM client_notes WHERE tenant_id = $1 AND client_id = $2 AND id = $3)`

	insertSQL = `INSERT INTO client_notes
		(id, tenant_id, client_id, author_user_id, kind, amends_note_id, session_date, body_enc, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	listSQL = `SELECT id::text, author_user_id::text, kind, amends_note_id::text, session_date, body_enc, created_at, synthetic
		FROM client_notes
		WHERE tenant_id = $1 AND client_id = $2
		ORDER BY created_at, id`
)

// Insert implements notes.Store.
func (s *Store) Insert(ctx context.Context, n notes.Note) error {
	n, err := notes.Check(n)
	if err != nil {
		return err
	}
	sealed, err := fieldcrypt.Seal(s.key, []byte(n.Body), BodyAAD(n.TenantID, n.ClientID, n.ID))
	if err != nil {
		return fmt.Errorf("notespg: seal note")
	}
	var amends any
	if n.AmendsNoteID != "" {
		amends = n.AmendsNoteID
	}
	err = tenancy.WithTenant(ctx, s.pool, n.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if n.Kind == notes.KindAddendum {
			var ok bool
			if err := tx.QueryRow(ctx, amendsSQL, n.TenantID, n.ClientID, n.AmendsNoteID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return notes.ErrNotFound
			}
		}
		_, err := tx.Exec(ctx, insertSQL, n.ID, n.TenantID, n.ClientID, n.AuthorUserID, n.Kind, amends,
			n.SessionDate, sealed, n.CreatedAt, n.Synthetic)
		return err
	})
	var pgErr *pgconn.PgError
	switch {
	case err == nil, errors.Is(err, notes.ErrNotFound):
		return err
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return notes.ErrDuplicate
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		// The client or author is not in this clinic.
		return notes.ErrNotFound
	default:
		return fmt.Errorf("notespg: insert note: %w", err)
	}
}

// ListForClient implements notes.Store. A text that does not open is an
// error: no note is returned half-read.
func (s *Store) ListForClient(ctx context.Context, tenantID, clientID string) ([]notes.Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) {
		return nil, notes.ErrInvalid
	}
	var out []notes.Note
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listSQL, tenantID, clientID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			n := notes.Note{TenantID: tenantID, ClientID: clientID}
			var (
				amends *string
				sealed []byte
				day    time.Time
			)
			if err := rows.Scan(&n.ID, &n.AuthorUserID, &n.Kind, &amends, &day, &sealed, &n.CreatedAt, &n.Synthetic); err != nil {
				return err
			}
			body, err := fieldcrypt.Open(s.key, sealed, BodyAAD(tenantID, clientID, n.ID))
			if err != nil {
				return errors.New("notespg: a note did not open")
			}
			n.Body = string(body)
			if amends != nil {
				n.AmendsNoteID = *amends
			}
			y, m, d := day.Date()
			n.SessionDate = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			n.CreatedAt = n.CreatedAt.UTC()
			out = append(out, n)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("notespg: list notes: %w", err)
	}
	return out, nil
}
