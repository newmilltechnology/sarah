// Package portalpg implements portal.Store on PostgreSQL, over the Portal
// module's tables (migrations 8001 to 8006).
//
// Answers and requesters are sealed with the field key before they leave the
// process and opened after they are read (internal/fieldcrypt, AES-GCM),
// bound to their tenant and row, so a sealed value moved to another row does
// not open. Every method checks its input before any query, runs inside
// tenancy.WithTenant, filters by tenant_id as well as row level security,
// and passes values only as bind parameters. A foreign key check bypasses
// row level security, so every reference to another row (a form, a link, a
// staff member) is also checked explicitly within the tenant. Using a link and
// deciding a request are single conditional UPDATEs, so two callers racing
// for the same row cannot both win. Nothing deletes a row.
package portalpg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/tenancy"
)

// Store is a portal.Store backed by PostgreSQL.
type Store struct {
	pool tenancy.Pool
	key  []byte
}

var _ portal.Store = (*Store)(nil)

// New returns a Store over pool that seals with key, the field key (32
// bytes).
func New(pool tenancy.Pool, key []byte) (*Store, error) {
	if pool == nil || len(key) != 32 {
		return nil, errors.New("portalpg: a pool and a 32-byte field key are required")
	}
	return &Store{pool: pool, key: append([]byte(nil), key...)}, nil
}

const linkCols = `id::text, tenant_id::text, subject_id::text, ref_id::text, purpose, verify, token_hash, created_by::text,
	created_at, expires_at, used_at, failed_checks, locked_at, revoked_at, synthetic`

const (
	insertLinkSQL = `INSERT INTO portal_links
		(id, tenant_id, subject_id, ref_id, purpose, verify, token_hash, created_by, created_at, expires_at, failed_checks, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 0, $11)`
	// linkOfSubmissionSQL reads, inside a CompleteLink's transaction, the
	// link a submission is made through: it must be marked used already.
	linkOfSubmissionSQL = `SELECT subject_id::text, COALESCE(ref_id::text, ''), purpose FROM portal_links
		WHERE tenant_id = $1 AND id = $2 AND used_at IS NOT NULL`
	linkByHashSQL = `SELECT ` + linkCols + ` FROM portal_links WHERE tenant_id = $1 AND token_hash = $2`
	linkByIDSQL   = `SELECT ` + linkCols + ` FROM portal_links WHERE tenant_id = $1 AND id = $2`
	// usable is the condition every change to an open link carries.
	usable    = `used_at IS NULL AND locked_at IS NULL AND revoked_at IS NULL AND expires_at > $3`
	failedSQL = `UPDATE portal_links
		SET failed_checks = failed_checks + 1,
		    locked_at = CASE WHEN failed_checks + 1 >= $4 THEN $3 ELSE NULL END
		WHERE tenant_id = $1 AND id = $2 AND ` + usable + `
		RETURNING failed_checks, locked_at IS NOT NULL`
	useSQL = `UPDATE portal_links SET used_at = $3
		WHERE tenant_id = $1 AND id = $2 AND ` + usable + `
		RETURNING id::text`
	revokeSQL = `UPDATE portal_links SET revoked_at = COALESCE(revoked_at, $3)
		WHERE tenant_id = $1 AND id = $2`

	insertFormSQL = `INSERT INTO portal_forms (id, tenant_id, name, version, fields, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`
	formByIDSQL = `SELECT name, version, fields, created_at, synthetic FROM portal_forms WHERE tenant_id = $1 AND id = $2`
	formsSQL    = `SELECT id::text, name, version, fields, created_at, synthetic FROM portal_forms WHERE tenant_id = $1 ORDER BY name, version`
	formOKSQL   = `SELECT EXISTS (SELECT 1 FROM portal_forms WHERE tenant_id = $1 AND id = $2 AND version = $3)`

	insertSubmissionSQL = `INSERT INTO portal_submissions
		(id, tenant_id, link_id, client_id, form_id, form_version, answers_enc, submitted_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	submissionCols   = `id::text, link_id::text, client_id::text, form_id::text, form_version, answers_enc, submitted_at, synthetic`
	submissionSQL    = `SELECT ` + submissionCols + ` FROM portal_submissions WHERE tenant_id = $1 AND id = $2`
	submissionsSQL   = `SELECT ` + submissionCols + ` FROM portal_submissions WHERE tenant_id = $1 AND client_id = $2 ORDER BY submitted_at, id`
	staffOKSQL       = `SELECT EXISTS (SELECT 1 FROM users WHERE tenant_id = $1 AND id = $2)`
	insertBookingSQL = `INSERT INTO portal_booking_requests
		(id, tenant_id, staff_id, appointment_type_id, starts_at, ends_at, requester_name_enc, requester_contact_enc,
		 status, created_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
	bookingCols = `id::text, staff_id::text, appointment_type_id::text, starts_at, ends_at,
		requester_name_enc, requester_contact_enc, status, created_at, decided_by::text, decided_at, appointment_id::text, synthetic`
	bookingSQL  = `SELECT ` + bookingCols + ` FROM portal_booking_requests WHERE tenant_id = $1 AND id = $2`
	bookingsSQL = `SELECT ` + bookingCols + ` FROM portal_booking_requests
		WHERE tenant_id = $1 AND ($2 = '' OR status = $2) ORDER BY created_at, id`
	decideSQL = `UPDATE portal_booking_requests SET status = $3, decided_by = $4, decided_at = $5, appointment_id = $7
		WHERE tenant_id = $1 AND id = $2 AND status = $6`
	bookingExistsSQL = `SELECT EXISTS (SELECT 1 FROM portal_booking_requests WHERE tenant_id = $1 AND id = $2)`
)

// micro cuts t to UTC whole microseconds.
func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// classify turns a PostgreSQL error into a portal error.
func classify(err error, what string) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, portal.ErrNotFound), errors.Is(err, portal.ErrLinkUnusable),
		errors.Is(err, portal.ErrBadTransition), errors.Is(err, portal.ErrDuplicate), errors.Is(err, portal.ErrInvalid):
		return err
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return portal.ErrDuplicate
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		return portal.ErrNotFound
	default:
		return fmt.Errorf("portalpg: %s: %w", what, err)
	}
}

func scanLink(row pgx.Row) (portal.Link, error) {
	var (
		l   portal.Link
		ref *string
	)
	err := row.Scan(&l.ID, &l.TenantID, &l.SubjectID, &ref, &l.Purpose, &l.Verify, &l.TokenHash, &l.CreatedBy,
		&l.CreatedAt, &l.ExpiresAt, &l.UsedAt, &l.FailedChecks, &l.LockedAt, &l.RevokedAt, &l.Synthetic)
	if errors.Is(err, pgx.ErrNoRows) {
		return portal.Link{}, portal.ErrNotFound
	}
	if err != nil {
		return portal.Link{}, err
	}
	if ref != nil {
		l.RefID = *ref
	}
	l.CreatedAt, l.ExpiresAt = l.CreatedAt.UTC(), l.ExpiresAt.UTC()
	for _, p := range []**time.Time{&l.UsedAt, &l.LockedAt, &l.RevokedAt} {
		if *p != nil {
			t := (*p).UTC()
			*p = &t
		}
	}
	return l, nil
}

// InsertLink implements portal.LinkStore. The link's ref is its purpose's
// to check (CheckRef, before the link is made); it is stored as given, NULL
// when empty.
func (s *Store) InsertLink(ctx context.Context, l portal.Link) error {
	l, err := portal.CheckLink(l)
	if err != nil {
		return err
	}
	var ref *string
	if l.RefID != "" {
		ref = &l.RefID
	}
	err = tenancy.WithTenant(ctx, s.pool, l.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertLinkSQL, l.ID, l.TenantID, l.SubjectID, ref, l.Purpose, l.Verify, l.TokenHash,
			l.CreatedBy, l.CreatedAt, l.ExpiresAt, l.Synthetic)
		return err
	})
	return classify(err, "insert link")
}

// LinkByTokenHash implements portal.LinkStore.
func (s *Store) LinkByTokenHash(ctx context.Context, tenantID string, hash []byte) (portal.Link, error) {
	if !ids.IsUUID(tenantID) || len(hash) != 32 {
		return portal.Link{}, portal.ErrInvalid
	}
	var l portal.Link
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		l, err = scanLink(tx.QueryRow(ctx, linkByHashSQL, tenantID, hash))
		return err
	})
	return l, classify(err, "link by token")
}

// LinkByID implements portal.LinkStore.
func (s *Store) LinkByID(ctx context.Context, tenantID, id string) (portal.Link, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.Link{}, portal.ErrInvalid
	}
	var l portal.Link
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		l, err = scanLink(tx.QueryRow(ctx, linkByIDSQL, tenantID, id))
		return err
	})
	return l, classify(err, "link by id")
}

// linkExists reports whether the clinic has link id, inside tx.
func linkExists(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM portal_links WHERE tenant_id = $1 AND id = $2)`, tenantID, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return portal.ErrNotFound
	}
	return portal.ErrLinkUnusable
}

// RecordFailedCheck implements portal.LinkStore.
func (s *Store) RecordFailedCheck(ctx context.Context, tenantID, id string, now time.Time, lockAt int) (int, bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || lockAt < 1 {
		return 0, false, portal.ErrInvalid
	}
	var (
		failed int
		locked bool
	)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, failedSQL, tenantID, id, micro(now), lockAt).Scan(&failed, &locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return linkExists(ctx, tx, tenantID, id)
		}
		return err
	})
	if err != nil {
		return 0, false, classify(err, "record failed check")
	}
	return failed, locked, nil
}

// UseLink implements portal.LinkStore.
func (s *Store) UseLink(ctx context.Context, tenantID, id string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return useLink(ctx, tx, tenantID, id, now)
	})
	return classify(err, "use link")
}

// useLink marks the link used inside tx, in one conditional UPDATE that
// also locks its row until tx ends: a second caller waits, then finds it
// used.
func useLink(ctx context.Context, tx pgx.Tx, tenantID, id string, now time.Time) error {
	var got string
	err := tx.QueryRow(ctx, useSQL, tenantID, id, micro(now)).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return linkExists(ctx, tx, tenantID, id)
	}
	return err
}

// CompleteLink implements portal.LinkStore: one transaction with the
// tenant set, in which the link is checked usable and marked used, fn runs,
// and the transaction commits only when fn returns nil.
func (s *Store) CompleteLink(ctx context.Context, tenantID, id string, now time.Time, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || fn == nil {
		return portal.ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := useLink(ctx, tx, tenantID, id, now); err != nil {
			return err
		}
		return fn(ctx, tx)
	})
	return classify(err, "complete link")
}

// RevokeLink implements portal.LinkStore.
func (s *Store) RevokeLink(ctx context.Context, tenantID, id string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, revokeSQL, tenantID, id, micro(now))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return portal.ErrNotFound
		}
		return nil
	})
	return classify(err, "revoke link")
}

// InsertForm implements portal.FormStore.
func (s *Store) InsertForm(ctx context.Context, f portal.Form) error {
	f, err := portal.CheckForm(f)
	if err != nil {
		return err
	}
	fields, err := json.Marshal(f.Fields)
	if err != nil {
		return portal.ErrInvalid
	}
	err = tenancy.WithTenant(ctx, s.pool, f.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertFormSQL, f.ID, f.TenantID, f.Name, f.Version, fields, f.CreatedAt, f.Synthetic)
		return err
	})
	return classify(err, "insert form")
}

// FormByID implements portal.FormStore.
func (s *Store) FormByID(ctx context.Context, tenantID, id string) (portal.Form, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.Form{}, portal.ErrInvalid
	}
	f := portal.Form{ID: id, TenantID: tenantID}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, formByIDSQL, tenantID, id).Scan(&f.Name, &f.Version, &raw, &f.CreatedAt, &f.Synthetic)
		if errors.Is(err, pgx.ErrNoRows) {
			return portal.ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &f.Fields); err != nil {
			return errors.New("portalpg: a form definition did not read")
		}
		return nil
	})
	if err != nil {
		return portal.Form{}, classify(err, "form by id")
	}
	f.CreatedAt = f.CreatedAt.UTC()
	return f, nil
}

// Submit implements portal.SubmissionStore: the link is used and the
// submission saved in one transaction (CompleteLink with InsertSubmission).
func (s *Store) Submit(ctx context.Context, sub portal.Submission) error {
	sub, err := portal.CheckSubmission(sub)
	if err != nil {
		return err
	}
	return s.CompleteLink(ctx, sub.TenantID, sub.LinkID, sub.SubmittedAt, func(ctx context.Context, tx pgx.Tx) error {
		return s.InsertSubmission(ctx, tx, sub)
	})
}

// InsertSubmission implements portal.SubmissionStore, on tx, the
// transaction of the CompleteLink that used the submission's link. It
// writes the portal's own table only.
func (s *Store) InsertSubmission(ctx context.Context, tx pgx.Tx, sub portal.Submission) error {
	if tx == nil {
		return portal.ErrInvalid
	}
	sub, err := portal.CheckSubmission(sub)
	if err != nil {
		return err
	}
	sealed, err := portal.SealAnswers(s.key, sub)
	if err != nil {
		return err
	}
	var formOK bool
	if err := tx.QueryRow(ctx, formOKSQL, sub.TenantID, sub.FormID, sub.FormVersion).Scan(&formOK); err != nil {
		return classify(err, "submission form")
	}
	if !formOK {
		return portal.ErrNotFound
	}
	var subjectID, refID, purpose string
	err = tx.QueryRow(ctx, linkOfSubmissionSQL, sub.TenantID, sub.LinkID).Scan(&subjectID, &refID, &purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		return portal.ErrLinkUnusable
	}
	if err != nil {
		return classify(err, "submission link")
	}
	if subjectID != sub.ClientID || refID != sub.FormID || purpose != portal.PurposeIntake {
		return portal.ErrLinkUnusable
	}
	_, err = tx.Exec(ctx, insertSubmissionSQL, sub.ID, sub.TenantID, sub.LinkID, sub.ClientID, sub.FormID,
		sub.FormVersion, sealed, sub.SubmittedAt, sub.Synthetic)
	return classify(err, "insert submission")
}

func (s *Store) scanSubmission(row pgx.Row, tenantID string) (portal.Submission, error) {
	sub := portal.Submission{TenantID: tenantID}
	var sealed []byte
	if err := row.Scan(&sub.ID, &sub.LinkID, &sub.ClientID, &sub.FormID, &sub.FormVersion, &sealed, &sub.SubmittedAt, &sub.Synthetic); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return portal.Submission{}, portal.ErrNotFound
		}
		return portal.Submission{}, err
	}
	a, err := portal.OpenAnswers(s.key, sealed, tenantID, sub.ClientID, sub.ID)
	if err != nil {
		return portal.Submission{}, errors.New("portalpg: a submission did not open")
	}
	sub.Answers = a
	sub.SubmittedAt = sub.SubmittedAt.UTC()
	return sub, nil
}

// SubmissionByID implements portal.SubmissionStore.
func (s *Store) SubmissionByID(ctx context.Context, tenantID, id string) (portal.Submission, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.Submission{}, portal.ErrInvalid
	}
	var sub portal.Submission
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		sub, err = s.scanSubmission(tx.QueryRow(ctx, submissionSQL, tenantID, id), tenantID)
		return err
	})
	return sub, classify(err, "submission by id")
}

// SubmissionsForClient implements portal.SubmissionStore.
func (s *Store) SubmissionsForClient(ctx context.Context, tenantID, clientID string) ([]portal.Submission, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) {
		return nil, portal.ErrInvalid
	}
	var out []portal.Submission
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, submissionsSQL, tenantID, clientID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			sub, err := s.scanSubmission(rows, tenantID)
			if err != nil {
				return err
			}
			out = append(out, sub)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, classify(err, "submissions for client")
	}
	return out, nil
}

// InsertBookingRequest implements portal.BookingStore. A staff member the
// business does not have is ErrNotFound.
func (s *Store) InsertBookingRequest(ctx context.Context, b portal.BookingRequest) error {
	b, err := portal.CheckBookingRequest(b)
	if err != nil {
		return err
	}
	name, contact, err := portal.SealRequester(s.key, b)
	if err != nil {
		return err
	}
	err = tenancy.WithTenant(ctx, s.pool, b.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, staffOKSQL, b.TenantID, b.StaffID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return portal.ErrNotFound
		}
		_, err := tx.Exec(ctx, insertBookingSQL, b.ID, b.TenantID, b.StaffID, b.AppointmentTypeID, b.Start, b.End,
			name, contact, b.Status, b.CreatedAt, b.Synthetic)
		return err
	})
	return classify(err, "insert booking request")
}

func (s *Store) scanBooking(row pgx.Row, tenantID string) (portal.BookingRequest, error) {
	b := portal.BookingRequest{TenantID: tenantID}
	var (
		name, contact []byte
		decidedBy     *string
		apptID        *string
	)
	if err := row.Scan(&b.ID, &b.StaffID, &b.AppointmentTypeID, &b.Start, &b.End, &name, &contact,
		&b.Status, &b.CreatedAt, &decidedBy, &b.DecidedAt, &apptID, &b.Synthetic); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return portal.BookingRequest{}, portal.ErrNotFound
		}
		return portal.BookingRequest{}, err
	}
	if err := portal.OpenRequester(s.key, name, contact, &b); err != nil {
		return portal.BookingRequest{}, errors.New("portalpg: a booking request did not open")
	}
	if decidedBy != nil {
		b.DecidedBy = *decidedBy
	}
	if apptID != nil {
		b.AppointmentID = *apptID
	}
	if b.DecidedAt != nil {
		t := b.DecidedAt.UTC()
		b.DecidedAt = &t
	}
	b.Start, b.End, b.CreatedAt = b.Start.UTC(), b.End.UTC(), b.CreatedAt.UTC()
	return b, nil
}

// BookingRequestByID implements portal.BookingStore.
func (s *Store) BookingRequestByID(ctx context.Context, tenantID, id string) (portal.BookingRequest, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return portal.BookingRequest{}, portal.ErrInvalid
	}
	var b portal.BookingRequest
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		b, err = s.scanBooking(tx.QueryRow(ctx, bookingSQL, tenantID, id), tenantID)
		return err
	})
	return b, classify(err, "booking request by id")
}

// BookingRequests implements portal.BookingStore.
func (s *Store) BookingRequests(ctx context.Context, tenantID, status string) ([]portal.BookingRequest, error) {
	if !ids.IsUUID(tenantID) || !portal.ValidStatusFilter(status) {
		return nil, portal.ErrInvalid
	}
	var out []portal.BookingRequest
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, bookingsSQL, tenantID, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			b, err := s.scanBooking(rows, tenantID)
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, classify(err, "booking requests")
	}
	return out, nil
}

// DecideBookingRequest implements portal.BookingStore. Only a pending
// request changes, in one conditional UPDATE.
func (s *Store) DecideBookingRequest(ctx context.Context, tenantID, id, status, decidedBy, appointmentID string, at time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) || !ids.IsUUID(decidedBy) || at.IsZero() {
		return portal.ErrInvalid
	}
	if !portal.CanDecide(portal.StatusPending, status) {
		return portal.ErrBadTransition
	}
	if !portal.CheckDecision(status, appointmentID) {
		return portal.ErrInvalid
	}
	var appt *string
	if appointmentID != "" {
		appt = &appointmentID
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, decideSQL, tenantID, id, status, decidedBy, micro(at), portal.StatusPending, appt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, bookingExistsSQL, tenantID, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return portal.ErrNotFound
		}
		return portal.ErrBadTransition
	})
	return classify(err, "decide booking request")
}

// Forms implements portal.FormStore.
func (s *Store) Forms(ctx context.Context, tenantID string) ([]portal.Form, error) {
	if !ids.IsUUID(tenantID) {
		return nil, portal.ErrInvalid
	}
	var out []portal.Form
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, formsSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			f := portal.Form{TenantID: tenantID}
			var raw []byte
			if err := rows.Scan(&f.ID, &f.Name, &f.Version, &raw, &f.CreatedAt, &f.Synthetic); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &f.Fields); err != nil {
				return errors.New("portalpg: a form definition did not read")
			}
			f.CreatedAt = f.CreatedAt.UTC()
			out = append(out, f)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, classify(err, "forms")
	}
	return out, nil
}

// LinksForSubject implements portal.LinkStore.
func (s *Store) LinksForSubject(ctx context.Context, tenantID, subjectID string) ([]portal.Link, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(subjectID) {
		return nil, portal.ErrInvalid
	}
	var out []portal.Link
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+linkCols+` FROM portal_links WHERE tenant_id = $1 AND subject_id = $2 ORDER BY created_at, id`, tenantID, subjectID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			l, err := scanLink(rows)
			if err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, classify(err, "links for subject")
	}
	return out, nil
}
