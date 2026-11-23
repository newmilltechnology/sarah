// Package msgpg implements messaging.Store on PostgreSQL, over the
// messaging_* tables (migrations 14001 to 14004).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the tenant, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Sealed values
// arrive sealed and leave sealed: this package never sees a subject, body or
// file name in clear.
package msgpg

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is malformed.
var ErrBadID = errors.New("msgpg: bad id")

// ErrStore is returned for a database failure; it carries no detail.
var ErrStore = errors.New("msgpg: store failed")

// Store is a messaging.Store backed by PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ messaging.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

var refRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func uuids(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func refs(list ...string) error {
	for _, r := range list {
		if !refRE.MatchString(r) {
			return ErrBadID
		}
	}
	return nil
}

func (s *Store) tx(ctx context.Context, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	err := tenancy.WithTenant(ctx, s.pool, tenantID, fn)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, messaging.ErrStoreNotFound), errors.Is(err, messaging.ErrStoreConflict), errors.Is(err, ErrBadID):
		return err
	default:
		return ErrStore
	}
}

const (
	convCols = `id::text, tenant_id::text, customer_id, subject_enc, status, created_by_kind, created_by, created_at,
		last_message_at, last_seq, last_staff_seq, last_staff_at, last_customer_seq, last_alert_seq,
		COALESCE(closed_by, ''), closed_at, synthetic`

	insertConvSQL = `INSERT INTO messaging_conversations (id, tenant_id, customer_id, subject_enc, status, created_by_kind,
		created_by, created_at, last_message_at, last_seq, last_staff_seq, last_staff_at, last_customer_seq, synthetic)
		VALUES ($1, $2, $3, $4, 'open', $5, $6, $7, $7, 1, $8, $9, $10, $11)`

	insertMsgSQL = `INSERT INTO messaging_messages (id, tenant_id, conversation_id, seq, author_kind, author_id, body_enc,
		created_at, synthetic) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	insertAttSQL = `INSERT INTO messaging_attachments (id, tenant_id, message_id, conversation_id, name_enc, content_type,
		size_bytes, sha256, status, created_by, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending', $9, $10, $11)`

	lockConvSQL = `SELECT status, last_seq FROM messaging_conversations WHERE tenant_id = $1 AND id = $2 FOR UPDATE`

	appendStaffSQL = `UPDATE messaging_conversations SET last_seq = $3, last_message_at = $4, last_staff_seq = $3,
		last_staff_at = $4, status = 'open', closed_by = NULL, closed_at = NULL WHERE tenant_id = $1 AND id = $2`

	appendCustomerSQL = `UPDATE messaging_conversations SET last_seq = $3, last_message_at = $4, last_customer_seq = $3
		WHERE tenant_id = $1 AND id = $2`

	getConvSQL = `SELECT ` + convCols + ` FROM messaging_conversations WHERE tenant_id = $1 AND id = $2`

	listConvSQL = `SELECT ` + convCols + ` FROM messaging_conversations WHERE tenant_id = $1
		AND ($2 = '' OR status = $2) AND ($3 = '' OR customer_id = $3)
		ORDER BY last_message_at DESC, id LIMIT $4`

	msgsSQL = `SELECT id::text, seq, author_kind, author_id, body_enc, created_at, synthetic FROM messaging_messages
		WHERE tenant_id = $1 AND conversation_id = $2 ORDER BY seq`

	attCols = `id::text, message_id::text, conversation_id::text, name_enc, content_type, size_bytes, sha256,
		COALESCE(upload_id::text, ''), status, created_by, created_at, synthetic`

	attsSQL = `SELECT ` + attCols + ` FROM messaging_attachments WHERE tenant_id = $1 AND conversation_id = $2 ORDER BY id`

	attSQL = `SELECT ` + attCols + ` FROM messaging_attachments WHERE tenant_id = $1 AND id = $2`

	closeSQL = `UPDATE messaging_conversations SET status = 'closed', closed_by = $3, closed_at = $4 WHERE tenant_id = $1 AND id = $2`

	openSQL = `UPDATE messaging_conversations SET status = 'open', closed_by = NULL, closed_at = NULL WHERE tenant_id = $1 AND id = $2`

	markReadSQL = `INSERT INTO messaging_reads (tenant_id, conversation_id, reader_kind, reader_id, last_read_seq, read_at)
		SELECT $1, $2, $3, $4, $5, $6 FROM messaging_conversations WHERE tenant_id = $1 AND id = $2
		ON CONFLICT (conversation_id, reader_kind, reader_id) DO UPDATE
		SET last_read_seq = GREATEST(messaging_reads.last_read_seq, EXCLUDED.last_read_seq), read_at = EXCLUDED.read_at`

	readsSQL = `SELECT conversation_id::text, last_read_seq FROM messaging_reads
		WHERE tenant_id = $1 AND reader_kind = $2 AND reader_id = $3 AND conversation_id = ANY($4::uuid[])`

	attachSQL = `UPDATE messaging_attachments SET upload_id = $3, status = 'ready'
		WHERE tenant_id = $1 AND id = $2 AND status = 'pending'`

	dueSQL = `SELECT ` + convCols + ` FROM messaging_conversations WHERE tenant_id = $1
		AND last_staff_seq > last_alert_seq AND last_staff_at <= $2 ORDER BY last_staff_at, id LIMIT $3`

	alertedSQL = `UPDATE messaging_conversations SET last_alert_seq = $3
		WHERE tenant_id = $1 AND id = $2 AND $3 > last_alert_seq AND $3 <= last_staff_seq`
)

func scanConv(row pgx.Row) (messaging.ConvRow, error) {
	var c messaging.ConvRow
	err := row.Scan(&c.ID, &c.TenantID, &c.CustomerID, &c.SubjectEnc, &c.Status, &c.CreatedByKind, &c.CreatedBy, &c.CreatedAt,
		&c.LastMessageAt, &c.LastSeq, &c.LastStaffSeq, &c.LastStaffAt, &c.LastCustomerSeq, &c.LastAlertSeq,
		&c.ClosedBy, &c.ClosedAt, &c.Synthetic)
	return c, err
}

func scanAtt(row pgx.Row, tenantID string) (messaging.AttRow, error) {
	a := messaging.AttRow{TenantID: tenantID}
	err := row.Scan(&a.ID, &a.MessageID, &a.ConversationID, &a.NameEnc, &a.ContentType, &a.Size, &a.SHA256,
		&a.UploadID, &a.Status, &a.CreatedBy, &a.CreatedAt, &a.Synthetic)
	return a, err
}

func checkMsg(m messaging.MsgRow) error {
	if err := uuids(m.ID, m.TenantID, m.ConversationID); err != nil {
		return err
	}
	if m.AuthorKind != messaging.KindStaff && m.AuthorKind != messaging.KindCustomer {
		return ErrBadID
	}
	return refs(m.AuthorID)
}

func checkAtts(atts []messaging.AttRow, tenantID, convID, msgID string) error {
	for _, a := range atts {
		if err := uuids(a.ID); err != nil {
			return err
		}
		if a.TenantID != tenantID || a.ConversationID != convID || a.MessageID != msgID || refs(a.CreatedBy) != nil {
			return ErrBadID
		}
	}
	return nil
}

func insertAtts(ctx context.Context, tx pgx.Tx, atts []messaging.AttRow) error {
	for _, a := range atts {
		if _, err := tx.Exec(ctx, insertAttSQL, a.ID, a.TenantID, a.MessageID, a.ConversationID, a.NameEnc, a.ContentType,
			a.Size, a.SHA256, a.CreatedBy, a.CreatedAt, a.Synthetic); err != nil {
			return err
		}
	}
	return nil
}

// Create implements messaging.Store.
func (s *Store) Create(ctx context.Context, c messaging.ConvRow, m messaging.MsgRow, atts []messaging.AttRow) error {
	if err := uuids(c.ID, c.TenantID); err != nil {
		return err
	}
	if err := refs(c.CustomerID, c.CreatedBy); err != nil {
		return err
	}
	if err := checkMsg(m); err != nil || m.TenantID != c.TenantID || m.ConversationID != c.ID || m.AuthorKind != c.CreatedByKind {
		return ErrBadID
	}
	if err := checkAtts(atts, c.TenantID, c.ID, m.ID); err != nil {
		return err
	}
	staffSeq, customerSeq := 0, 0
	var staffAt *time.Time
	if m.AuthorKind == messaging.KindStaff {
		staffSeq, staffAt = 1, &m.CreatedAt
	} else {
		customerSeq = 1
	}
	return s.tx(ctx, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertConvSQL, c.ID, c.TenantID, c.CustomerID, c.SubjectEnc, c.CreatedByKind, c.CreatedBy,
			m.CreatedAt, staffSeq, staffAt, customerSeq, c.Synthetic); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, insertMsgSQL, m.ID, m.TenantID, m.ConversationID, 1, m.AuthorKind, m.AuthorID, m.BodyEnc,
			m.CreatedAt, m.Synthetic); err != nil {
			return err
		}
		return insertAtts(ctx, tx, atts)
	})
}

// Append implements messaging.Store.
func (s *Store) Append(ctx context.Context, tenantID, convID string, m messaging.MsgRow, atts []messaging.AttRow, reopen bool) (int, error) {
	if err := uuids(tenantID, convID); err != nil {
		return 0, err
	}
	if err := checkMsg(m); err != nil || m.TenantID != tenantID || m.ConversationID != convID {
		return 0, ErrBadID
	}
	if err := checkAtts(atts, tenantID, convID, m.ID); err != nil {
		return 0, err
	}
	if m.AuthorKind == messaging.KindCustomer && (reopen || len(atts) > 0) {
		return 0, ErrBadID
	}
	var seq int
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var last int
		if err := tx.QueryRow(ctx, lockConvSQL, tenantID, convID).Scan(&status, &last); errors.Is(err, pgx.ErrNoRows) {
			return messaging.ErrStoreNotFound
		} else if err != nil {
			return err
		}
		if (status == messaging.StatusClosed && !reopen) || last >= messaging.MaxMessages {
			return messaging.ErrStoreConflict
		}
		seq = last + 1
		if _, err := tx.Exec(ctx, insertMsgSQL, m.ID, tenantID, convID, seq, m.AuthorKind, m.AuthorID, m.BodyEnc, m.CreatedAt, m.Synthetic); err != nil {
			return err
		}
		update := appendCustomerSQL
		if m.AuthorKind == messaging.KindStaff {
			update = appendStaffSQL
		}
		if _, err := tx.Exec(ctx, update, tenantID, convID, seq, m.CreatedAt); err != nil {
			return err
		}
		return insertAtts(ctx, tx, atts)
	})
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// Get implements messaging.Store.
func (s *Store) Get(ctx context.Context, tenantID, convID string) (messaging.ConvRow, error) {
	if err := uuids(tenantID, convID); err != nil {
		return messaging.ConvRow{}, err
	}
	var c messaging.ConvRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanConv(tx.QueryRow(ctx, getConvSQL, tenantID, convID))
		if errors.Is(err, pgx.ErrNoRows) {
			return messaging.ErrStoreNotFound
		}
		return err
	})
	return c, err
}

func collectConvs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]messaging.ConvRow, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []messaging.ConvRow
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// List implements messaging.Store.
func (s *Store) List(ctx context.Context, tenantID string, f messaging.Filter) ([]messaging.ConvRow, error) {
	if err := uuids(tenantID); err != nil {
		return nil, err
	}
	if f.CustomerID != "" && refs(f.CustomerID) != nil {
		return nil, ErrBadID
	}
	if f.Status != "" && f.Status != messaging.StatusOpen && f.Status != messaging.StatusClosed {
		return nil, ErrBadID
	}
	var out []messaging.ConvRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = collectConvs(ctx, tx, listConvSQL, tenantID, f.Status, f.CustomerID, messaging.MaxList)
		return err
	})
	return out, err
}

// Messages implements messaging.Store.
func (s *Store) Messages(ctx context.Context, tenantID, convID string) ([]messaging.MsgRow, []messaging.AttRow, error) {
	if err := uuids(tenantID, convID); err != nil {
		return nil, nil, err
	}
	var msgs []messaging.MsgRow
	var atts []messaging.AttRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM messaging_conversations WHERE tenant_id = $1 AND id = $2`, tenantID, convID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return messaging.ErrStoreNotFound
		}
		rows, err := tx.Query(ctx, msgsSQL, tenantID, convID)
		if err != nil {
			return err
		}
		for rows.Next() {
			m := messaging.MsgRow{TenantID: tenantID, ConversationID: convID}
			if err := rows.Scan(&m.ID, &m.Seq, &m.AuthorKind, &m.AuthorID, &m.BodyEnc, &m.CreatedAt, &m.Synthetic); err != nil {
				rows.Close()
				return err
			}
			msgs = append(msgs, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		arows, err := tx.Query(ctx, attsSQL, tenantID, convID)
		if err != nil {
			return err
		}
		defer arows.Close()
		for arows.Next() {
			a, err := scanAtt(arows, tenantID)
			if err != nil {
				return err
			}
			atts = append(atts, a)
		}
		return arows.Err()
	})
	return msgs, atts, err
}

// SetStatus implements messaging.Store.
func (s *Store) SetStatus(ctx context.Context, tenantID, convID, status, by string, at time.Time) error {
	if err := uuids(tenantID, convID); err != nil {
		return err
	}
	if status == messaging.StatusClosed && refs(by) != nil {
		return ErrBadID
	}
	if status != messaging.StatusClosed && status != messaging.StatusOpen {
		return ErrBadID
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var tag interface{ RowsAffected() int64 }
		var err error
		if status == messaging.StatusClosed {
			tag, err = tx.Exec(ctx, closeSQL, tenantID, convID, by, at)
		} else {
			tag, err = tx.Exec(ctx, openSQL, tenantID, convID)
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return messaging.ErrStoreNotFound
		}
		return nil
	})
}

// MarkRead implements messaging.Store.
func (s *Store) MarkRead(ctx context.Context, tenantID, convID, readerKind, readerID string, seq int, at time.Time) error {
	if err := uuids(tenantID, convID); err != nil {
		return err
	}
	if (readerKind != messaging.KindStaff && readerKind != messaging.KindCustomer) || refs(readerID) != nil || seq < 0 {
		return ErrBadID
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, markReadSQL, tenantID, convID, readerKind, readerID, seq, at)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return messaging.ErrStoreNotFound
		}
		return nil
	})
}

// Reads implements messaging.Store.
func (s *Store) Reads(ctx context.Context, tenantID, readerKind, readerID string, convIDs []string) (map[string]int, error) {
	if err := uuids(tenantID); err != nil {
		return nil, err
	}
	if err := uuids(convIDs...); err != nil {
		return nil, err
	}
	if (readerKind != messaging.KindStaff && readerKind != messaging.KindCustomer) || refs(readerID) != nil {
		return nil, ErrBadID
	}
	out := make(map[string]int, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, readsSQL, tenantID, readerKind, readerID, convIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			out[id] = n
		}
		return rows.Err()
	})
	return out, err
}

// Attachment implements messaging.Store.
func (s *Store) Attachment(ctx context.Context, tenantID, attID string) (messaging.AttRow, error) {
	if err := uuids(tenantID, attID); err != nil {
		return messaging.AttRow{}, err
	}
	var a messaging.AttRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		a, err = scanAtt(tx.QueryRow(ctx, attSQL, tenantID, attID), tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return messaging.ErrStoreNotFound
		}
		return err
	})
	return a, err
}

// AttachUpload implements messaging.Store.
func (s *Store) AttachUpload(ctx context.Context, tenantID, attID, uploadID string) error {
	if err := uuids(tenantID, attID, uploadID); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, attachSQL, tenantID, attID, uploadID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return messaging.ErrStoreConflict
		}
		return nil
	})
}

// DueAlerts implements messaging.Store.
func (s *Store) DueAlerts(ctx context.Context, tenantID string, before time.Time) ([]messaging.ConvRow, error) {
	if err := uuids(tenantID); err != nil {
		return nil, err
	}
	var out []messaging.ConvRow
	err := s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = collectConvs(ctx, tx, dueSQL, tenantID, before, messaging.MaxList)
		return err
	})
	return out, err
}

// SetAlerted implements messaging.Store.
func (s *Store) SetAlerted(ctx context.Context, tenantID, convID string, seq int) error {
	if err := uuids(tenantID, convID); err != nil {
		return err
	}
	return s.tx(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, alertedSQL, tenantID, convID, seq)
		return err
	})
}
