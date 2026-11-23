// Package taskspg implements taskssvc.Store on PostgreSQL over the tasks
// module's tables (migrations 13001-13004).
//
// Every operation runs inside tenancy.WithTenant, so row level security
// scopes the transaction to the tenant, and every value is bound as a
// parameter. Ids that are not canonical uuids are refused before the
// database. Database errors come back as a fixed message with at most the
// SQLSTATE code, never the server's detail text. Nothing here deletes a row.
package taskspg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/tenancy"
)

// Errors New and the store return before the database.
var (
	ErrMissingPool = errors.New("taskspg: missing pool")
	ErrInvalid     = errors.New("taskspg: invalid value")
)

// Store is a taskssvc.Store backed by PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ taskssvc.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// dbErr is a fixed operation message plus the SQLSTATE code when there was
// one. It holds no original error, so server detail can never ride along.
type dbErr struct{ operation, code string }

func (e dbErr) Error() string {
	if e.code == "" {
		return "taskspg: " + e.operation
	}
	return fmt.Sprintf("taskspg: %s (SQLSTATE %s)", e.operation, e.code)
}

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
)

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func classify(err error) error {
	switch sqlState(err) {
	case uniqueViolation:
		return taskssvc.ErrDuplicate
	case foreignKeyViolation:
		return taskssvc.ErrNotFound
	}
	return err
}

func final(operation string, err error) error {
	if err == nil {
		return nil
	}
	for _, keep := range []error{tenancy.ErrInvalidTenantID, ErrInvalid, taskssvc.ErrNotFound, taskssvc.ErrDuplicate, taskssvc.ErrConflict} {
		if errors.Is(err, keep) {
			return err
		}
	}
	if _, ok := tasks.IsFieldError(err); ok {
		return err
	}
	if _, ok := err.(dbErr); ok {
		return err
	}
	return dbErr{operation: operation, code: sqlState(err)}
}

func (s *Store) tx(ctx context.Context, tenantID, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalid
	}
	return final(operation, tenancy.WithTenant(ctx, s.pool, tenantID, fn))
}

func one(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return taskssvc.ErrNotFound
	}
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

type scanner interface{ Scan(dest ...any) error }

func collect[T any](rows pgx.Rows, scan func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const itemCols = `id::text, tenant_id::text, owner_type, owner_id, category, title, details, priority, emergency, status,
	due_at, scheduled_for, closed_at, COALESCE(assignee_user_id::text, ''), COALESCE(assignee_vendor_id::text, ''),
	COALESCE(requester_kind, ''), COALESCE(requester_id, ''), COALESCE(decline_reason, ''), COALESCE(created_by::text, ''),
	synthetic, created_at, updated_at`

func scanItem(row scanner) (tasks.Item, error) {
	var it tasks.Item
	var priority, status, kind string
	var due, sched, closed *time.Time
	if err := row.Scan(&it.ID, &it.TenantID, &it.OwnerType, &it.OwnerID, &it.Category, &it.Title, &it.Details, &priority,
		&it.Emergency, &status, &due, &sched, &closed, &it.AssigneeUserID, &it.AssigneeVendorID, &kind, &it.Requester.ID,
		&it.DeclineReason, &it.CreatedBy, &it.Synthetic, &it.CreatedAt, &it.UpdatedAt); err != nil {
		return tasks.Item{}, err
	}
	it.Priority, it.Status, it.Requester.Kind = tasks.Priority(priority), tasks.Status(status), tasks.RequesterKind(kind)
	it.DueAt, it.ScheduledFor, it.ClosedAt = utcPtr(due), utcPtr(sched), utcPtr(closed)
	it.CreatedAt, it.UpdatedAt = it.CreatedAt.UTC(), it.UpdatedAt.UTC()
	return it, nil
}

// assigneeInTenant checks the assigned user is an enabled, non-vendor user
// of the item's tenant: the users key alone would take any tenant's user.
// The vendor key is (tenant_id, id), so it holds on its own.
func assigneeInTenant(ctx context.Context, tx pgx.Tx, it tasks.Item) error {
	if it.AssigneeUserID == "" {
		return nil
	}
	ok, err := staffAssignable(ctx, tx, it.TenantID, it.AssigneeUserID)
	if err != nil {
		return err
	}
	if !ok {
		return taskssvc.ErrNotFound
	}
	return nil
}

func staffAssignable(ctx context.Context, tx pgx.Tx, tenantID, userID string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND tenant_id = $2::uuid
		AND disabled_at IS NULL AND role <> 'vendor')`, userID, tenantID).Scan(&ok)
	return ok, err
}

// InsertItem implements taskssvc.Store.
func (s *Store) InsertItem(ctx context.Context, it tasks.Item) error {
	if err := it.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, it.TenantID, "insert item", func(ctx context.Context, tx pgx.Tx) error {
		if err := assigneeInTenant(ctx, tx, it); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO work_items
			(id, tenant_id, owner_type, owner_id, category, title, details, priority, emergency, status, due_at, scheduled_for,
			 closed_at, assignee_user_id, assignee_vendor_id, requester_kind, requester_id, decline_reason, created_by, synthetic,
			 created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::uuid, $15::uuid, $16, $17, $18,
			 $19::uuid, $20, $21, $22)`,
			it.ID, it.TenantID, it.OwnerType, it.OwnerID, it.Category, it.Title, it.Details, string(it.Priority), it.Emergency,
			string(it.Status), it.DueAt, it.ScheduledFor, it.ClosedAt, nullable(it.AssigneeUserID), nullable(it.AssigneeVendorID),
			nullable(string(it.Requester.Kind)), nullable(it.Requester.ID), nullable(it.DeclineReason), nullable(it.CreatedBy),
			it.Synthetic, it.CreatedAt.UTC(), it.UpdatedAt.UTC())
		return classify(err)
	})
}

// GetItem implements taskssvc.Store.
func (s *Store) GetItem(ctx context.Context, tenantID, id string) (tasks.Item, error) {
	if !ids.IsUUID(id) {
		return tasks.Item{}, taskssvc.ErrNotFound
	}
	var it tasks.Item
	err := s.tx(ctx, tenantID, "get item", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		it, err = scanItem(tx.QueryRow(ctx, `SELECT `+itemCols+` FROM work_items WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return it, err
}

// UpdateItem implements taskssvc.Store.
func (s *Store) UpdateItem(ctx context.Context, it tasks.Item, from tasks.Status) error {
	if err := it.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, it.TenantID, "update item", func(ctx context.Context, tx pgx.Tx) error {
		if err := assigneeInTenant(ctx, tx, it); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE work_items SET status = $3, scheduled_for = $4, closed_at = $5, priority = $6,
			details = $7, due_at = $8, assignee_user_id = $9::uuid, assignee_vendor_id = $10::uuid, decline_reason = $11,
			updated_at = $12
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND status = $13`,
			it.ID, it.TenantID, string(it.Status), it.ScheduledFor, it.ClosedAt, string(it.Priority), it.Details, it.DueAt,
			nullable(it.AssigneeUserID), nullable(it.AssigneeVendorID), nullable(it.DeclineReason), it.UpdatedAt.UTC(), string(from))
		if err != nil {
			return classify(err)
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_items WHERE id = $1::uuid AND tenant_id = $2::uuid)`,
			it.ID, it.TenantID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return taskssvc.ErrConflict
		}
		return taskssvc.ErrNotFound
	})
}

// ListItems implements taskssvc.Store.
func (s *Store) ListItems(ctx context.Context, tenantID string, f taskssvc.Filter) ([]tasks.Item, error) {
	if f.AssigneeUserID != "" && !ids.IsUUID(f.AssigneeUserID) || f.AssigneeVendorID != "" && !ids.IsUUID(f.AssigneeVendorID) {
		return nil, ErrInvalid
	}
	statuses := make([]string, 0, len(f.Statuses))
	for _, st := range f.Statuses {
		statuses = append(statuses, string(st))
	}
	limit := f.Limit
	if limit <= 0 || limit > taskssvc.MaxList {
		limit = taskssvc.MaxList
	}
	order := "created_at DESC, id DESC"
	if f.OldestFirst {
		order = "created_at ASC, id ASC"
	}
	var out []tasks.Item
	err := s.tx(ctx, tenantID, "list items", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+itemCols+` FROM work_items WHERE tenant_id = $1::uuid
			AND ($2 = '' OR owner_type = $2) AND ($3 = '' OR owner_id = $3)
			AND (cardinality($4::text[]) = 0 OR status = ANY($4::text[]))
			AND (NOT $5 OR status NOT IN ('declined', 'done', 'cancelled'))
			AND ($6 = '' OR assignee_user_id = NULLIF($6, '')::uuid)
			AND ($7 = '' OR assignee_vendor_id = NULLIF($7, '')::uuid)
			AND ($8 = '' OR (requester_kind = $8 AND requester_id = $9))
			AND ($10::timestamptz IS NULL OR due_at < $10::timestamptz)
			ORDER BY `+order+` LIMIT $11`,
			tenantID, f.OwnerType, f.OwnerID, statuses, f.OpenOnly, f.AssigneeUserID, f.AssigneeVendorID,
			string(f.Requester.Kind), f.Requester.ID, f.DueBefore, limit)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanItem)
		return err
	})
	return out, err
}

// StaffAssignable implements taskssvc.Store.
func (s *Store) StaffAssignable(ctx context.Context, tenantID, userID string) (bool, error) {
	if !ids.IsUUID(userID) {
		return false, nil
	}
	var ok bool
	err := s.tx(ctx, tenantID, "staff assignable", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ok, err = staffAssignable(ctx, tx, tenantID, userID)
		return err
	})
	return ok, err
}

const commentCols = `id::text, tenant_id::text, item_id::text, COALESCE(author_user_id::text, ''), COALESCE(author_kind, ''),
	COALESCE(author_id, ''), body, shared, erased_at, synthetic, created_at`

func scanComment(row scanner) (tasks.Comment, error) {
	var c tasks.Comment
	var kind string
	var erased *time.Time
	if err := row.Scan(&c.ID, &c.TenantID, &c.ItemID, &c.AuthorUserID, &kind, &c.AuthorRequester.ID, &c.Body, &c.Shared,
		&erased, &c.Synthetic, &c.CreatedAt); err != nil {
		return tasks.Comment{}, err
	}
	c.AuthorRequester.Kind, c.ErasedAt, c.CreatedAt = tasks.RequesterKind(kind), utcPtr(erased), c.CreatedAt.UTC()
	return c, nil
}

// InsertComment implements taskssvc.Store.
func (s *Store) InsertComment(ctx context.Context, c tasks.Comment) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, c.TenantID, "insert comment", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO work_item_comments
			(id, tenant_id, item_id, author_user_id, author_kind, author_id, body, shared, erased_at, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11)`,
			c.ID, c.TenantID, c.ItemID, nullable(c.AuthorUserID), nullable(string(c.AuthorRequester.Kind)),
			nullable(c.AuthorRequester.ID), c.Body, c.Shared, c.ErasedAt, c.Synthetic, c.CreatedAt.UTC())
		return classify(err)
	})
}

// ListComments implements taskssvc.Store.
func (s *Store) ListComments(ctx context.Context, tenantID, itemID string, sharedOnly bool) ([]tasks.Comment, error) {
	if !ids.IsUUID(itemID) {
		return nil, taskssvc.ErrNotFound
	}
	var out []tasks.Comment
	err := s.tx(ctx, tenantID, "list comments", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+commentCols+` FROM work_item_comments
			WHERE tenant_id = $1::uuid AND item_id = $2::uuid AND (shared OR NOT $3)
			ORDER BY created_at, id`, tenantID, itemID, sharedOnly)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanComment)
		return err
	})
	return out, err
}

// EraseRequester implements taskssvc.Store.
func (s *Store) EraseRequester(ctx context.Context, tenantID string, r tasks.Requester, at time.Time) (int, int, error) {
	if !r.Valid() {
		return 0, 0, ErrInvalid
	}
	var items, comments int
	err := s.tx(ctx, tenantID, "erase requester", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE work_items SET requester_kind = NULL, requester_id = NULL
			WHERE tenant_id = $1::uuid AND requester_kind = $2 AND requester_id = $3`, tenantID, string(r.Kind), r.ID)
		if err != nil {
			return err
		}
		items = int(tag.RowsAffected())
		tag, err = tx.Exec(ctx, `UPDATE work_item_comments SET body = $4, erased_at = $5
			WHERE tenant_id = $1::uuid AND author_kind = $2 AND author_id = $3 AND erased_at IS NULL`,
			tenantID, string(r.Kind), r.ID, tasks.ErasedBody, at.UTC())
		if err != nil {
			return err
		}
		comments = int(tag.RowsAffected())
		return nil
	})
	return items, comments, err
}
