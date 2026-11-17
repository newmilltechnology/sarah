// Package pgstore implements audit.Store on PostgreSQL, over the audit_log
// table the core migrations create.
//
// Every method runs inside tenancy.WithTenant for the tenant it is given, so
// row level security scopes the transaction, and every query also filters by
// tenant_id. Values reach PostgreSQL only as bind parameters; no query is
// built from an event's content.
//
// audit.Event's PrevHash and Hash are 64 character lower-case hex strings
// while the prev_hash and hash columns are bytea, so hex is decoded to 32
// bytes on write and encoded back on read. At is stored in UTC as
// timestamptz, which keeps whole microseconds, and read back in UTC. An
// empty ActorUserID is stored as NULL in its uuid column and read back as "";
// object_id and source are text columns whose NULLs read back as "" too.
//
// Append takes pg_advisory_xact_lock on the tenant id before reading the
// chain's last hash, so two server processes appending at once cannot fork
// one tenant's chain: the loser reads the winner's hash, finds its own
// PrevHash stale and refuses with ErrChainConflict without writing.
package pgstore

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/tenancy"
)

// Refused before anything runs against the database. An error's text never
// carries an event's field values.
var (
	// ErrInvalidTenantID is returned when TenantID is not a lower-case
	// canonical uuid. A uuid column reads back lower-case, so an upper-case
	// id would change the event's hash on a round trip.
	ErrInvalidTenantID = errors.New("pgstore: tenant id is not a lower-case canonical uuid")
	// ErrInvalidActorUserID is returned when a non-empty ActorUserID is not
	// a lower-case canonical uuid.
	ErrInvalidActorUserID = errors.New("pgstore: actor user id is not a lower-case canonical uuid")
	// ErrInvalidAt is returned when At has sub-microsecond digits. PostgreSQL
	// timestamptz keeps whole microseconds, so such an At could never hash
	// the same after a read back. audit.Writer truncates At before hashing.
	ErrInvalidAt = errors.New("pgstore: event time has sub-microsecond digits; timestamptz keeps whole microseconds")
	// ErrInvalidPrevHash is returned when PrevHash is not 64 lower-case hex
	// characters.
	ErrInvalidPrevHash = errors.New("pgstore: prev hash is not 64 lower-case hex characters")
	// ErrInvalidHash is returned when Hash is not 64 lower-case hex
	// characters.
	ErrInvalidHash = errors.New("pgstore: hash is not 64 lower-case hex characters")
	// ErrChainConflict is returned by Append when the event's PrevHash is
	// not the hash of the tenant's last event, nor audit.GenesisPrevHash for
	// a tenant with no events. The transaction is rolled back, so the
	// refused event is not written. It is audit.ErrChainConflict itself, so
	// errors.Is matches from either package.
	ErrChainConflict = audit.ErrChainConflict
	// ErrMixedTenants is audit.ErrMixedTenants: AppendChained was given
	// events for more than one tenant and wrote nothing.
	ErrMixedTenants = audit.ErrMixedTenants
)

// Store is an audit.Store backed by the audit_log table.
type Store struct {
	pool tenancy.Pool
}

var _ audit.Store = (*Store)(nil)

// New returns a Store that appends to and reads from the audit_log table
// over pool.
func New(pool tenancy.Pool) *Store {
	return &Store{pool: pool}
}

const (
	lockChainSQL = `SELECT pg_advisory_xact_lock(hashtext('audit:' || $1))`

	lastEventSQL = `SELECT actor_user_id::text, "at", action, object_type, object_id, outcome, source, prev_hash, hash
		FROM audit_log
		WHERE tenant_id = $1
		ORDER BY id DESC
		LIMIT 1`

	lastHashSQL = `SELECT hash
		FROM audit_log
		WHERE tenant_id = $1
		ORDER BY id DESC
		LIMIT 1`

	allEventsSQL = `SELECT actor_user_id::text, "at", action, object_type, object_id, outcome, source, prev_hash, hash
		FROM audit_log
		WHERE tenant_id = $1
		ORDER BY id`

	insertEventSQL = `INSERT INTO audit_log
		(tenant_id, "at", actor_user_id, action, object_type, object_id, outcome, source, prev_hash, hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
)

// Last implements Store: it returns the audit_log row with the highest id
// for tenantID, and whether there was one.
func (s *Store) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return audit.Event{}, false, ErrInvalidTenantID
	}
	var (
		last  audit.Event
		found bool
	)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		e, err := scanEvent(tenantID, tx.QueryRow(ctx, lastEventSQL, tenant))
		switch {
		case err == nil:
			last, found = e, true
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		default:
			return fmt.Errorf("pgstore: read last audit event: %w", err)
		}
	})
	if err != nil {
		return audit.Event{}, false, err
	}
	return last, found, nil
}

// All implements Store: it returns tenantID's events ordered by id
// ascending.
func (s *Store) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return nil, ErrInvalidTenantID
	}
	var events []audit.Event
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, allEventsSQL, tenant)
		if err != nil {
			return fmt.Errorf("pgstore: query audit chain: %w", err)
		}
		defer rows.Close()
		events = nil
		for rows.Next() {
			e, err := scanEvent(tenantID, rows)
			if err != nil {
				return fmt.Errorf("pgstore: read audit chain: %w", err)
			}
			events = append(events, e)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("pgstore: read audit chain: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

// Append implements Store. Before any query it refuses an At with
// sub-microsecond digits, a TenantID or non-empty ActorUserID that is not a
// lower-case canonical uuid, and a PrevHash or Hash that is not 64 lower-case
// hex characters. Then, in one transaction: it takes
// pg_advisory_xact_lock(hashtext('audit:' || tenant id)), reads the tenant's
// last hash, refuses with ErrChainConflict unless e.PrevHash is that hash
// (or audit.GenesisPrevHash when the tenant has no rows), and inserts.
func (s *Store) Append(ctx context.Context, e audit.Event) error {
	tenant, ok := parseCanonicalUUID(e.TenantID)
	if !ok {
		return ErrInvalidTenantID
	}
	var actor [16]byte
	if e.ActorUserID != "" {
		if actor, ok = parseCanonicalUUID(e.ActorUserID); !ok {
			return ErrInvalidActorUserID
		}
	}
	if hasSubMicroseconds(e.At) {
		return ErrInvalidAt
	}
	prevHash, prevErr := hexToHashBytes(e.PrevHash)
	if prevErr != nil {
		return ErrInvalidPrevHash
	}
	hash, hashErr := hexToHashBytes(e.Hash)
	if hashErr != nil {
		return ErrInvalidHash
	}

	return tenancy.WithTenant(ctx, s.pool, e.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		want, err := lockAndReadHead(ctx, tx, e.TenantID, tenant)
		if err != nil {
			return err
		}
		if e.PrevHash != want {
			return ErrChainConflict
		}
		return insertEvent(ctx, tx, tenant, actor, e, prevHash, hash)
	})
}

// var _ audit.ChainStore keeps Store's AppendChained in step with the
// interface.
var _ audit.ChainStore = (*Store)(nil)

// AppendChained implements audit.ChainStore. Before any query it refuses
// mixed tenants (ErrMixedTenants) and, per event, the same bad TenantID,
// ActorUserID and At that Append refuses; PrevHash and Hash are not checked,
// because AppendChained sets them. Then, in one transaction under
// tenancy.WithTenant: it takes the same pg_advisory_xact_lock as Append,
// reads the tenant's head hash, and computes and inserts each event in
// order. Any error rolls the whole batch back. An empty slice is a no-op.
func (s *Store) AppendChained(ctx context.Context, events []audit.Event) error {
	if len(events) == 0 {
		return nil
	}
	tenantID := events[0].TenantID
	for i := 1; i < len(events); i++ {
		if events[i].TenantID != tenantID {
			return ErrMixedTenants
		}
	}
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return ErrInvalidTenantID
	}
	batch := make([]audit.Event, len(events))
	copy(batch, events)
	actors := make([][16]byte, len(batch))
	for i := range batch {
		if batch[i].ActorUserID != "" {
			if actors[i], ok = parseCanonicalUUID(batch[i].ActorUserID); !ok {
				return ErrInvalidActorUserID
			}
		}
		if hasSubMicroseconds(batch[i].At) {
			return ErrInvalidAt
		}
	}

	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		prev, err := lockAndReadHead(ctx, tx, tenantID, tenant)
		if err != nil {
			return err
		}
		for i := range batch {
			e := batch[i]
			e.PrevHash = prev
			e.Hash = audit.ComputeHash(e)
			prevHash, err := hexToHashBytes(e.PrevHash)
			if err != nil {
				return fmt.Errorf("pgstore: chain head: %w", err)
			}
			hash, err := hexToHashBytes(e.Hash)
			if err != nil {
				return fmt.Errorf("pgstore: computed hash: %w", err)
			}
			if err := insertEvent(ctx, tx, tenant, actors[i], e, prevHash, hash); err != nil {
				return err
			}
			prev = e.Hash
		}
		return nil
	})
}

// lockAndReadHead takes the tenant's chain lock for the transaction and
// returns the hash of its last event, or audit.GenesisPrevHash when it has
// none.
func lockAndReadHead(ctx context.Context, tx pgx.Tx, tenantID string, tenant [16]byte) (string, error) {
	if _, err := tx.Exec(ctx, lockChainSQL, tenantID); err != nil {
		return "", fmt.Errorf("pgstore: lock audit chain: %w", err)
	}
	var lastHash []byte
	err := tx.QueryRow(ctx, lastHashSQL, tenant).Scan(&lastHash)
	switch {
	case err == nil:
		last, err := hashBytesToHex(lastHash)
		if err != nil {
			return "", fmt.Errorf("pgstore: read last audit hash: %w", err)
		}
		return last, nil
	case errors.Is(err, pgx.ErrNoRows):
		return audit.GenesisPrevHash, nil
	default:
		return "", fmt.Errorf("pgstore: read last audit hash: %w", err)
	}
}

// insertEvent writes one audit_log row. An empty ActorUserID is stored as
// NULL.
func insertEvent(ctx context.Context, tx pgx.Tx, tenant, actor [16]byte, e audit.Event, prevHash, hash []byte) error {
	var actorArg any
	if e.ActorUserID != "" {
		actorArg = actor
	}
	if _, err := tx.Exec(ctx, insertEventSQL,
		tenant, e.At.UTC(), actorArg,
		e.Action, e.ObjectType, nilIfEmpty(e.ObjectID),
		e.Outcome, nilIfEmpty(e.Source),
		prevHash, hash,
	); err != nil {
		return fmt.Errorf("pgstore: insert audit event: %w", err)
	}
	return nil
}

// rowScanner is satisfied by pgx.Row and by *pgx.Rows while iterating.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanEvent builds one audit.Event from a row of eventColumns. TenantID
// comes from the call, not from the row: the query already filtered by it.
func scanEvent(tenantID string, src rowScanner) (audit.Event, error) {
	var (
		e        audit.Event
		actor    *string
		objectID *string
		source   *string
		prevHash []byte
		hash     []byte
	)
	if err := src.Scan(&actor, &e.At, &e.Action, &e.ObjectType, &objectID, &e.Outcome, &source, &prevHash, &hash); err != nil {
		return audit.Event{}, err
	}
	prevHex, err := hashBytesToHex(prevHash)
	if err != nil {
		return audit.Event{}, err
	}
	hashHex, err := hashBytesToHex(hash)
	if err != nil {
		return audit.Event{}, err
	}
	e.TenantID = tenantID
	e.ActorUserID = textFromNull(actor)
	e.ObjectID = textFromNull(objectID)
	e.Source = textFromNull(source)
	e.At = e.At.In(time.UTC)
	e.PrevHash = prevHex
	e.Hash = hashHex
	return e, nil
}

// hexToHashBytes decodes a 64 character lower-case hex hash into its 32
// bytes. Upper-case or any other length is refused.
func hexToHashBytes(s string) ([]byte, error) {
	if len(s) != 64 {
		return nil, errors.New("pgstore: hash is not 64 characters")
	}
	for i := 0; i < len(s); i++ {
		if _, ok := hexDigit(s[i]); !ok {
			return nil, errors.New("pgstore: hash is not lower-case hex")
		}
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, errors.New("pgstore: hash is not lower-case hex")
	}
	return b, nil
}

// hashBytesToHex encodes a stored hash back to a 64 character lower-case hex
// string. A NULL or empty column reads back as ""; any other length is a
// corrupt row.
func hashBytesToHex(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	if len(b) != 32 {
		return "", fmt.Errorf("pgstore: stored hash is %d bytes; want 32", len(b))
	}
	return hex.EncodeToString(b), nil
}

// parseCanonicalUUID parses a lower-case canonical uuid into its 16 bytes.
// A uuid column reads back lower-case, so an upper-case id would change an
// event's hash on a round trip and is refused.
func parseCanonicalUUID(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 36 {
		return b, false
	}
	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return [16]byte{}, false
			}
			continue
		}
		v, ok := hexDigit(s[i])
		if !ok {
			return [16]byte{}, false
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	return b, true
}

// hexDigit returns the value of a lower-case hex digit. Upper-case is not a
// hex digit here: ids and hashes must be lower-case.
func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}

// nilIfEmpty stores an empty text value as NULL.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// textFromNull reads a NULL text value back as the empty string.
func textFromNull(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// hasSubMicroseconds reports whether t's instant has digits finer than a
// microsecond, which PostgreSQL timestamptz cannot store.
func hasSubMicroseconds(t time.Time) bool {
	return t.UTC().Nanosecond()%1000 != 0
}
