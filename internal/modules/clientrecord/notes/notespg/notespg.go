// Package notespg implements notes.Store on PostgreSQL, over the
// client_notes table (Client Record module migration 1004).
//
// A note's text is sealed with the field key before it leaves the process
// and opened after it is read (internal/fieldcrypt, AES-GCM), bound to its
// clinic, client and note id, so a sealed text moved to another row does not
// open. Every method checks its input before any query, runs inside
// tenancy.WithTenant, filters by tenant_id as well as row level security,
// and passes values only as bind parameters.
//
// client_notes is insert-only: the app role cannot change or delete a note.
// Drafts live in progress_note_drafts (Progress Notes migration 3002), sealed
// under their own prefix. Signing is one transaction: the draft's text is
// opened, sealed again for client_notes and inserted there with the draft's
// id, then the draft is closed with signed_note_id set and its text emptied.
// Discarding closes the draft with its text emptied; nothing is deleted.
// This package needs Client Record 1005 and Progress Notes 3002 applied
// (internal/allmigrations).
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

var _ notes.DraftStore = (*Store)(nil)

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

// DraftAAD binds a sealed draft text to its clinic, client and draft.
func DraftAAD(tenantID, clientID, noteID string) []byte {
	return []byte("progress_note_drafts.body_enc:" + tenantID + ":" + clientID + ":" + noteID)
}

const (
	amendsSQL = `SELECT EXISTS (SELECT 1 FROM client_notes WHERE tenant_id = $1 AND client_id = $2 AND id = $3)`

	insertSQL = `INSERT INTO client_notes
		(id, tenant_id, client_id, author_user_id, kind, amends_note_id, session_date, body_enc, created_at, synthetic,
		 format, appointment_id, signed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	insertDraftSQL = `INSERT INTO progress_note_drafts
		(id, tenant_id, client_id, author_user_id, kind, amends_note_id, session_date, body_enc, created_at, synthetic,
		 format, appointment_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	noteColumns = `id::text, author_user_id::text, kind, amends_note_id::text, session_date, body_enc, created_at, synthetic,
		'signed', format, appointment_id::text, COALESCE(signed_at, created_at), NULL::timestamptz`

	draftColumns = `id::text, author_user_id::text, kind, amends_note_id::text, session_date, body_enc, created_at, synthetic,
		'draft', format, appointment_id::text, NULL::timestamptz, updated_at`

	openDraft = `signed_at IS NULL AND discarded_at IS NULL`

	listSQL = `SELECT ` + noteColumns + ` FROM client_notes WHERE tenant_id = $1 AND client_id = $2
		UNION ALL
		SELECT ` + draftColumns + ` FROM progress_note_drafts WHERE tenant_id = $1 AND client_id = $2 AND ` + openDraft + `
		ORDER BY 7, 1`

	getNoteSQL  = `SELECT ` + noteColumns + ` FROM client_notes WHERE tenant_id = $1 AND client_id = $2 AND id = $3`
	getDraftSQL = `SELECT ` + draftColumns + ` FROM progress_note_drafts
		WHERE tenant_id = $1 AND client_id = $2 AND id = $3 AND ` + openDraft

	lockDraftSQL = `SELECT author_user_id::text, signed_at IS NOT NULL, discarded_at IS NOT NULL
		FROM progress_note_drafts WHERE tenant_id = $1 AND client_id = $2 AND id = $3 FOR UPDATE`

	updateDraftSQL = `UPDATE progress_note_drafts
		SET format = $4, appointment_id = $5, session_date = $6, body_enc = $7, updated_at = $8
		WHERE tenant_id = $1 AND client_id = $2 AND id = $3 AND ` + openDraft

	readDraftSQL = `SELECT kind, amends_note_id::text, session_date, body_enc, created_at, synthetic, format, appointment_id::text
		FROM progress_note_drafts WHERE tenant_id = $1 AND client_id = $2 AND id = $3`

	closeSignedSQL = `UPDATE progress_note_drafts SET signed_at = $4, signed_note_id = $3, body_enc = ''
		WHERE tenant_id = $1 AND client_id = $2 AND id = $3 AND ` + openDraft

	discardSQL = `UPDATE progress_note_drafts SET discarded_at = now(), body_enc = ''
		WHERE tenant_id = $1 AND client_id = $2 AND id = $3 AND ` + openDraft
)

// orNil turns an empty id or a zero time into SQL NULL.
func orNil[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// storeErr maps database errors to the notes errors.
func storeErr(what string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil, errors.Is(err, notes.ErrNotFound), errors.Is(err, notes.ErrSigned):
		return err
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return notes.ErrDuplicate
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		// The client, author or amended note is not in this clinic.
		return notes.ErrNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "P0001":
		// The drafts table's guard refused: the draft is closed.
		return notes.ErrSigned
	default:
		return fmt.Errorf("notespg: %s: %w", what, err)
	}
}

// Insert implements notes.Store. A draft goes into progress_note_drafts, a
// signed note into client_notes.
func (s *Store) Insert(ctx context.Context, n notes.Note) error {
	n, err := notes.Check(n)
	if err != nil {
		return err
	}
	draft := n.Status == notes.StatusDraft
	aad := BodyAAD(n.TenantID, n.ClientID, n.ID)
	if draft {
		aad = DraftAAD(n.TenantID, n.ClientID, n.ID)
	}
	sealed, err := fieldcrypt.Seal(s.key, []byte(n.Body), aad)
	if err != nil {
		return fmt.Errorf("notespg: seal note")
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
		if draft {
			_, err := tx.Exec(ctx, insertDraftSQL, n.ID, n.TenantID, n.ClientID, n.AuthorUserID, n.Kind, orNil(n.AmendsNoteID),
				n.SessionDate, sealed, n.CreatedAt, n.Synthetic, n.Format, orNil(n.AppointmentID), orNil(n.UpdatedAt))
			return err
		}
		_, err := tx.Exec(ctx, insertSQL, n.ID, n.TenantID, n.ClientID, n.AuthorUserID, n.Kind, orNil(n.AmendsNoteID),
			n.SessionDate, sealed, n.CreatedAt, n.Synthetic, n.Format, orNil(n.AppointmentID), orNil(n.SignedAt))
		return err
	})
	return storeErr("insert note", err)
}

// ListForClient implements notes.Store: the client's signed notes and every
// open draft, oldest first (the Service shows a draft to its author only).
// A text that does not open is an error: no note is returned half-read.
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
			n, err := s.scan(rows, tenantID, clientID)
			if err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("notespg: list notes: %w", err)
	}
	return out, nil
}

// scan reads one row in the order of noteColumns or draftColumns and opens
// its text under the prefix its status names.
func (s *Store) scan(row pgx.Row, tenantID, clientID string) (notes.Note, error) {
	n := notes.Note{TenantID: tenantID, ClientID: clientID}
	var (
		amends, appt      *string
		sealed            []byte
		day               time.Time
		signedAt, updated *time.Time
	)
	if err := row.Scan(&n.ID, &n.AuthorUserID, &n.Kind, &amends, &day, &sealed, &n.CreatedAt, &n.Synthetic,
		&n.Status, &n.Format, &appt, &signedAt, &updated); err != nil {
		return notes.Note{}, err
	}
	aad := BodyAAD(tenantID, clientID, n.ID)
	if n.Status == notes.StatusDraft {
		aad = DraftAAD(tenantID, clientID, n.ID)
	}
	body, err := fieldcrypt.Open(s.key, sealed, aad)
	if err != nil {
		return notes.Note{}, errors.New("notespg: a note did not open")
	}
	n.Body = string(body)
	if amends != nil {
		n.AmendsNoteID = *amends
	}
	if appt != nil {
		n.AppointmentID = *appt
	}
	if signedAt != nil {
		n.SignedAt = signedAt.UTC()
	}
	if updated != nil {
		n.UpdatedAt = updated.UTC()
	}
	y, m, d := day.Date()
	n.SessionDate = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	n.CreatedAt = n.CreatedAt.UTC()
	return n, nil
}

// Get implements notes.DraftStore: a signed note, or an open draft.
func (s *Store) Get(ctx context.Context, tenantID, clientID, noteID string) (notes.Note, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(noteID) {
		return notes.Note{}, notes.ErrInvalid
	}
	var out notes.Note
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{getNoteSQL, getDraftSQL} {
			n, err := s.scan(tx.QueryRow(ctx, q, tenantID, clientID, noteID), tenantID, clientID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			out = n
			return err
		}
		return notes.ErrNotFound
	})
	switch {
	case err == nil:
		return out, nil
	case errors.Is(err, notes.ErrNotFound):
		return notes.Note{}, err
	default:
		return notes.Note{}, fmt.Errorf("notespg: get note: %w", err)
	}
}

// ownDraft runs fn in a transaction once the draft is locked and found to be
// the author's and open: ErrNotFound for no such draft, another author's or
// a discarded one; ErrSigned for a signed one or a note that was never a
// draft.
func (s *Store) ownDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID, what string,
	fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) || !ids.IsUUID(noteID) || !ids.IsUUID(authorUserID) {
		return notes.ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			author            string
			signed, discarded bool
		)
		err := tx.QueryRow(ctx, lockDraftSQL, tenantID, clientID, noteID).Scan(&author, &signed, &discarded)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			var final bool
			if err := tx.QueryRow(ctx, amendsSQL, tenantID, clientID, noteID).Scan(&final); err != nil {
				return err
			}
			if final {
				return notes.ErrSigned
			}
			return notes.ErrNotFound
		case err != nil:
			return err
		case author != authorUserID, discarded:
			return notes.ErrNotFound
		case signed:
			return notes.ErrSigned
		}
		return fn(ctx, tx)
	})
	return storeErr(what, err)
}

// one checks that an update touched exactly one row.
func one(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return notes.ErrSigned
	}
	return nil
}

// UpdateDraft implements notes.DraftStore.
func (s *Store) UpdateDraft(ctx context.Context, n notes.Note) error {
	n, err := notes.Check(n)
	if err != nil {
		return err
	}
	if n.Status != notes.StatusDraft {
		return notes.ErrInvalid
	}
	sealed, err := fieldcrypt.Seal(s.key, []byte(n.Body), DraftAAD(n.TenantID, n.ClientID, n.ID))
	if err != nil {
		return fmt.Errorf("notespg: seal note")
	}
	return s.ownDraft(ctx, n.TenantID, n.ClientID, n.ID, n.AuthorUserID, "update draft", func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, updateDraftSQL, n.TenantID, n.ClientID, n.ID,
			n.Format, orNil(n.AppointmentID), n.SessionDate, sealed, orNil(n.UpdatedAt)))
	})
}

// SignDraft implements notes.DraftStore: in one transaction the final note
// is inserted into client_notes with the draft's id, and the draft is closed.
func (s *Store) SignDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string, signedAt time.Time) error {
	if signedAt.IsZero() {
		return notes.ErrInvalid
	}
	at := signedAt.UTC().Truncate(time.Microsecond)
	return s.ownDraft(ctx, tenantID, clientID, noteID, authorUserID, "sign draft", func(ctx context.Context, tx pgx.Tx) error {
		var (
			kind, format string
			amends, appt *string
			day, created time.Time
			sealed       []byte
			synthetic    bool
		)
		if err := tx.QueryRow(ctx, readDraftSQL, tenantID, clientID, noteID).Scan(
			&kind, &amends, &day, &sealed, &created, &synthetic, &format, &appt); err != nil {
			return err
		}
		body, err := fieldcrypt.Open(s.key, sealed, DraftAAD(tenantID, clientID, noteID))
		if err != nil {
			return errors.New("a draft did not open")
		}
		final, err := fieldcrypt.Seal(s.key, body, BodyAAD(tenantID, clientID, noteID))
		clear(body)
		if err != nil {
			return errors.New("seal note")
		}
		if _, err := tx.Exec(ctx, insertSQL, noteID, tenantID, clientID, authorUserID, kind, amends,
			day, final, created, synthetic, format, appt, at); err != nil {
			return err
		}
		return one(tx.Exec(ctx, closeSignedSQL, tenantID, clientID, noteID, at))
	})
}

// DeleteDraft implements notes.DraftStore. The draft is marked discarded and
// its text emptied; the row stays.
func (s *Store) DeleteDraft(ctx context.Context, tenantID, clientID, noteID, authorUserID string) error {
	return s.ownDraft(ctx, tenantID, clientID, noteID, authorUserID, "discard draft", func(ctx context.Context, tx pgx.Tx) error {
		return one(tx.Exec(ctx, discardSQL, tenantID, clientID, noteID))
	})
}
