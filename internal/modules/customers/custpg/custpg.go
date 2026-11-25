// Package custpg implements custsvc.Store on PostgreSQL over the Customers
// module's clients, client_contact_prefs and client_emergency_contacts
// tables (SQL names unchanged).
//
// Every read runs inside tenancy.WithTenant, so row level security scopes the
// transaction to the tenant; every statement that picks rows also binds
// tenant_id to the tenant, so no query depends on RLS alone. No value is ever
// formatted into SQL and every value is bound as a parameter. A missing customer,
// a missing contact prefs row and a missing emergency contact are not errors:
// they mean no channels, no voicemail and an empty emergency contact. Any other
// database failure is returned wrapped in a fixed message that carries no row
// value.
//
// Insert accepts only synthetic records that pass customers.Validate and
// writes them in one tenant transaction: the customer row, its contact prefs row
// and its emergency contact when any field of it is set. All three rows carry
// synthetic = true.
package custpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("custpg: missing pool")

// Store is a custsvc.Store backed by the Customers module's tables.
type Store struct {
	pool tenancy.Pool
}

var _ custsvc.Store = (*Store)(nil)

// New returns a Store over pool. It refuses a nil pool before any use.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// custpgDBError is a fixed operation message plus, when there was one, the
// PostgreSQL SQLSTATE code. It holds no original error, so a PgError's Detail
// field can never ride along. It is not a wrapper: errors.As cannot find a
// *pgconn.PgError in it.
type custpgDBError struct {
	operation string
	code      string
}

func (e custpgDBError) Error() string {
	if e.code == "" {
		return "custpg: " + e.operation
	}
	return fmt.Sprintf("custpg: %s (SQLSTATE %s)", e.operation, e.code)
}

// dbError turns a database error into a fixed message carrying the SQLSTATE
// code when the error is a *pgconn.PgError. It never wraps the original error.
func dbError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return custpgDBError{operation: operation, code: pgErr.Code}
	}
	return custpgDBError{operation: operation}
}

// finalError keeps a validation error or an already fixed database error, and
// turns any other database error into a fixed message with its SQLSTATE code.
func finalError(operation string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) {
		return err
	}
	if _, ok := err.(custpgDBError); ok {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return custpgDBError{operation: operation, code: pgErr.Code}
	}
	return err
}

// channelFlags returns which reminder channels are enabled in prefs.
func channelFlags(prefs customers.ContactPrefs) (allowEmail, allowSMS bool) {
	for _, ch := range prefs.Channels {
		switch ch {
		case custapi.ChannelEmail:
			allowEmail = true
		case custapi.ChannelSMS:
			allowSMS = true
		}
	}
	return allowEmail, allowSMS
}

// channelsFromFlags returns the channels in the order Get builds them.
func channelsFromFlags(allowEmail, allowSMS bool) []custapi.Channel {
	channels := make([]custapi.Channel, 0, 2)
	if allowEmail {
		channels = append(channels, custapi.ChannelEmail)
	}
	if allowSMS {
		channels = append(channels, custapi.ChannelSMS)
	}
	return channels
}

const (
	clientSelectSQL = `SELECT id::text, tenant_id::text, legal_name, preferred_name, pronouns,
		date_of_birth, phone, email, address_line1, address_line2, city, region, postal_code,
		status, archived_at, synthetic, created_at, updated_at,
		given_name, middle_name, family_name, suffix, erased_at
		FROM clients
		WHERE id = $1 AND tenant_id = $2`

	prefsSelectSQL = `SELECT allow_email, allow_sms, allow_voicemail
		FROM client_contact_prefs
		WHERE client_id = $1 AND tenant_id = $2`

	contactSelectSQL = `SELECT name, relationship, phone
		FROM client_emergency_contacts
		WHERE client_id = $1 AND tenant_id = $2
		ORDER BY created_at, id
		LIMIT 1`

	insertClientSQL = `INSERT INTO clients
		(id, tenant_id, legal_name, preferred_name, pronouns, date_of_birth, phone, email,
		 address_line1, address_line2, city, region, postal_code, status, archived_at,
		 synthetic, created_at, updated_at, given_name, middle_name, family_name, suffix)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, true, $16, $17, $18, $19, $20, $21)`

	insertPrefsSQL = `INSERT INTO client_contact_prefs
		(client_id, tenant_id, allow_email, allow_sms, allow_voicemail, synthetic)
		VALUES ($1, $2, $3, $4, $5, true)`

	insertContactSQL = `INSERT INTO client_emergency_contacts
		(client_id, tenant_id, name, relationship, phone, synthetic)
		VALUES ($1, $2, $3, $4, $5, true)`

	listClientsSQL = `SELECT id::text, tenant_id::text, legal_name, preferred_name, pronouns,
		date_of_birth, phone, email, address_line1, address_line2, city, region, postal_code,
		status, archived_at, synthetic, created_at, updated_at,
		given_name, middle_name, family_name, suffix, erased_at
		FROM clients
		WHERE tenant_id = $1
		ORDER BY legal_name, id`

	listPrefsSQL = `SELECT client_id::text, allow_email, allow_sms, allow_voicemail
		FROM client_contact_prefs
		WHERE tenant_id = $1`

	listContactsSQL = `SELECT DISTINCT ON (client_id) client_id::text, name, relationship, phone
		FROM client_emergency_contacts
		WHERE tenant_id = $1
		ORDER BY client_id, created_at, id`

	updateClientSQL = `UPDATE clients
		SET legal_name = $3, preferred_name = $4, pronouns = $5, date_of_birth = $6,
			phone = $7, email = $8, address_line1 = $9, address_line2 = $10,
			city = $11, region = $12, postal_code = $13, updated_at = $14,
			given_name = $15, middle_name = $16, family_name = $17, suffix = $18
		WHERE id = $1 AND tenant_id = $2 AND status <> 'archived'`

	updatePrefsSQL = `UPDATE client_contact_prefs
		SET allow_email = $3, allow_sms = $4, allow_voicemail = $5, updated_at = $6
		WHERE client_id = $1 AND tenant_id = $2`

	updateContactSQL = `UPDATE client_emergency_contacts
		SET name = $3, relationship = $4, phone = $5, updated_at = $6
		WHERE tenant_id = $2 AND id = (
			SELECT id
			FROM client_emergency_contacts
			WHERE client_id = $1 AND tenant_id = $2
			ORDER BY created_at, id
			LIMIT 1
		)`

	updateStatusSQL = `UPDATE clients
		SET status = $4, archived_at = $5, updated_at = $6
		WHERE id = $1 AND tenant_id = $2 AND status = $3 AND erased_at IS NULL`
)

// Get implements custsvc.Store. It returns the customer row and whether it was
// found. A tenantID or customerID that is not a uuid returns not found without
// touching the database. pgx.ErrNoRows for the customer row is not found, and
// ErrNoRows for a missing prefs row or emergency contact is an absent value, not
// an error.
func (s *Store) Get(ctx context.Context, tenantID, customerID string) (customers.Customer, bool, error) {
	id, ok := uuidBytes(customerID)
	if !ok {
		return customers.Customer{}, false, nil
	}
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return customers.Customer{}, false, nil
	}

	var c customers.Customer
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			idText     string
			tenantText string
			legalName  string
			preferred  *string
			pronouns   *string
			dob        *time.Time
			phone      *string
			email      *string
			address1   *string
			address2   *string
			city       *string
			region     *string
			postal     *string
			status     string
			archivedAt *time.Time
			synthetic  bool
			createdAt  time.Time
			updatedAt  time.Time
			given      *string
			middle     *string
			family     *string
			suffix     *string
			erasedAt   *time.Time
		)
		err := tx.QueryRow(ctx, clientSelectSQL, id, tenant).Scan(
			&idText, &tenantText, &legalName, &preferred, &pronouns, &dob,
			&phone, &email, &address1, &address2, &city, &region, &postal,
			&status, &archivedAt, &synthetic, &createdAt, &updatedAt,
			&given, &middle, &family, &suffix, &erasedAt,
		)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return dbError("read client record", err)
		}

		c = customers.Customer{
			ID:            idText,
			TenantID:      tenantText,
			LegalName:     legalName,
			PreferredName: textFromNull(preferred),
			Pronouns:      textFromNull(pronouns),
			DateOfBirth:   timeFromNull(dob),
			Phone:         textFromNull(phone),
			Email:         textFromNull(email),
			AddressLine1:  textFromNull(address1),
			AddressLine2:  textFromNull(address2),
			City:          textFromNull(city),
			Region:        textFromNull(region),
			PostalCode:    textFromNull(postal),
			Status:        customers.Status(status),
			CreatedAt:     createdAt,
			UpdatedAt:     updatedAt,
			ArchivedAt:    archivedAt,
			ErasedAt:      erasedAt,
			GivenName:     textFromNull(given),
			MiddleName:    textFromNull(middle),
			FamilyName:    textFromNull(family),
			Suffix:        textFromNull(suffix),
			Synthetic:     synthetic,
		}

		var allowEmail, allowSMS, allowVoicemail bool
		err = tx.QueryRow(ctx, prefsSelectSQL, id, tenant).Scan(&allowEmail, &allowSMS, &allowVoicemail)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No prefs row: no channels and no voicemail.
		case err != nil:
			return dbError("read contact prefs", err)
		default:
			channels := make([]custapi.Channel, 0, 2)
			if allowEmail {
				channels = append(channels, custapi.ChannelEmail)
			}
			if allowSMS {
				channels = append(channels, custapi.ChannelSMS)
			}
			c.ContactPrefs = customers.ContactPrefs{
				Channels:       channels,
				AllowVoicemail: allowVoicemail,
			}
		}

		var name, relationship, contactPhone *string
		err = tx.QueryRow(ctx, contactSelectSQL, id, tenant).Scan(&name, &relationship, &contactPhone)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No emergency contact: the zero value.
		case err != nil:
			return dbError("read emergency contact", err)
		default:
			c.EmergencyContact = customers.EmergencyContact{
				Name:         textFromNull(name),
				Relationship: textFromNull(relationship),
				Phone:        textFromNull(contactPhone),
			}
		}

		found = true
		return nil
	})
	if err != nil {
		return customers.Customer{}, false, finalError("read client record", err)
	}
	return c, found, nil
}

// Insert writes a synthetic customer record for seeding and later write paths.
// It refuses a record that is not synthetic or that fails customers.Validate
// before touching the database. Then, in one tenant transaction, it inserts the
// customer row, its contact prefs row and its emergency contact when any field of
// that contact is set, each row carrying synthetic = true.
func (s *Store) Insert(ctx context.Context, c customers.Customer) error {
	if err := customers.Validate(c); err != nil {
		return err
	}
	id, ok := uuidBytes(c.ID)
	if !ok {
		return customers.ErrInvalidCustomer
	}
	tenant, ok := uuidBytes(c.TenantID)
	if !ok {
		return customers.ErrInvalidCustomer
	}

	var dobArg any
	if !c.DateOfBirth.IsZero() {
		dobArg = c.DateOfBirth
	}
	var archivedArg any
	if c.ArchivedAt != nil {
		archivedArg = *c.ArchivedAt
	}

	err := tenancy.WithTenant(ctx, s.pool, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertClientSQL,
			id, tenant, c.LegalName, nilIfEmpty(c.PreferredName), nilIfEmpty(c.Pronouns),
			dobArg, nilIfEmpty(c.Phone), nilIfEmpty(c.Email),
			nilIfEmpty(c.AddressLine1), nilIfEmpty(c.AddressLine2),
			nilIfEmpty(c.City), nilIfEmpty(c.Region), nilIfEmpty(c.PostalCode),
			string(c.Status), archivedArg, c.CreatedAt, c.UpdatedAt,
			nilIfEmpty(c.GivenName), nilIfEmpty(c.MiddleName), nilIfEmpty(c.FamilyName), nilIfEmpty(c.Suffix),
		); err != nil {
			return dbError("insert client record", err)
		}

		var allowEmail, allowSMS bool
		for _, ch := range c.ContactPrefs.Channels {
			switch ch {
			case custapi.ChannelEmail:
				allowEmail = true
			case custapi.ChannelSMS:
				allowSMS = true
			}
		}
		if _, err := tx.Exec(ctx, insertPrefsSQL,
			id, tenant, allowEmail, allowSMS, c.ContactPrefs.AllowVoicemail,
		); err != nil {
			return dbError("insert contact prefs", err)
		}

		ec := c.EmergencyContact
		if ec.Name != "" || ec.Relationship != "" || ec.Phone != "" {
			if _, err := tx.Exec(ctx, insertContactSQL,
				id, tenant, nilIfEmpty(ec.Name), nilIfEmpty(ec.Relationship), nilIfEmpty(ec.Phone),
			); err != nil {
				return dbError("insert emergency contact", err)
			}
		}
		return nil
	})
	if err != nil {
		return finalError("insert client record", err)
	}
	return nil
}

// List returns every customer of tenantID, sorted by legal_name then id, with the
// contact prefs and earliest emergency contact read exactly as Get reads them.
// It uses one query per table inside one tenant transaction. A tenant with no
// customers yields an empty slice, not a nil one.
func (s *Store) List(ctx context.Context, tenantID string) ([]customers.Customer, error) {
	clients := make([]customers.Customer, 0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listClientsSQL, tenantID)
		if err != nil {
			return dbError("list client records", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				idText     string
				tenantText string
				legalName  string
				preferred  *string
				pronouns   *string
				dob        *time.Time
				phone      *string
				email      *string
				address1   *string
				address2   *string
				city       *string
				region     *string
				postal     *string
				status     string
				archivedAt *time.Time
				synthetic  bool
				createdAt  time.Time
				updatedAt  time.Time
				given      *string
				middle     *string
				family     *string
				suffix     *string
				erasedAt   *time.Time
			)
			if err := rows.Scan(
				&idText, &tenantText, &legalName, &preferred, &pronouns, &dob,
				&phone, &email, &address1, &address2, &city, &region, &postal,
				&status, &archivedAt, &synthetic, &createdAt, &updatedAt,
				&given, &middle, &family, &suffix, &erasedAt,
			); err != nil {
				return dbError("read client record", err)
			}
			clients = append(clients, customers.Customer{
				ID:            idText,
				TenantID:      tenantText,
				LegalName:     legalName,
				PreferredName: textFromNull(preferred),
				Pronouns:      textFromNull(pronouns),
				DateOfBirth:   timeFromNull(dob),
				Phone:         textFromNull(phone),
				Email:         textFromNull(email),
				AddressLine1:  textFromNull(address1),
				AddressLine2:  textFromNull(address2),
				City:          textFromNull(city),
				Region:        textFromNull(region),
				PostalCode:    textFromNull(postal),
				Status:        customers.Status(status),
				CreatedAt:     createdAt,
				UpdatedAt:     updatedAt,
				ArchivedAt:    archivedAt,
				ErasedAt:      erasedAt,
				GivenName:     textFromNull(given),
				MiddleName:    textFromNull(middle),
				FamilyName:    textFromNull(family),
				Suffix:        textFromNull(suffix),
				Synthetic:     synthetic,
			})
		}
		if err := rows.Err(); err != nil {
			return dbError("read client record", err)
		}

		prefs := make(map[string]customers.ContactPrefs)
		rows, err = tx.Query(ctx, listPrefsSQL, tenantID)
		if err != nil {
			return dbError("list contact prefs", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				customerID     string
				allowEmail     bool
				allowSMS       bool
				allowVoicemail bool
			)
			if err := rows.Scan(&customerID, &allowEmail, &allowSMS, &allowVoicemail); err != nil {
				return dbError("read contact prefs", err)
			}
			prefs[customerID] = customers.ContactPrefs{
				Channels:       channelsFromFlags(allowEmail, allowSMS),
				AllowVoicemail: allowVoicemail,
			}
		}
		if err := rows.Err(); err != nil {
			return dbError("read contact prefs", err)
		}

		contacts := make(map[string]customers.EmergencyContact)
		rows, err = tx.Query(ctx, listContactsSQL, tenantID)
		if err != nil {
			return dbError("list emergency contacts", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				customerID   string
				name         *string
				relationship *string
				phone        *string
			)
			if err := rows.Scan(&customerID, &name, &relationship, &phone); err != nil {
				return dbError("read emergency contact", err)
			}
			contacts[customerID] = customers.EmergencyContact{
				Name:         textFromNull(name),
				Relationship: textFromNull(relationship),
				Phone:        textFromNull(phone),
			}
		}
		if err := rows.Err(); err != nil {
			return dbError("read emergency contact", err)
		}

		for i := range clients {
			if p, ok := prefs[clients[i].ID]; ok {
				clients[i].ContactPrefs = p
			}
			if ec, ok := contacts[clients[i].ID]; ok {
				clients[i].EmergencyContact = ec
			}
		}
		return nil
	})
	if err != nil {
		return nil, finalError("list client records", err)
	}
	return clients, nil
}

// UpdateDetails updates the mutable fields of c in c.TenantID. It refuses a
// record that fails customers.Validate before touching the database. In one
// tenant transaction it updates every customers column except id, tenant_id,
// status, archived_at, created_at and synthetic, and sets updated_at to
// c.UpdatedAt, but only where the id and tenant_id match and the stored status is
// not archived. Zero rows means the customer is not there under that tenant or it is
// archived, and nothing else is touched: the prefs and emergency contact rows
// are left as they were. It then updates the contact prefs row, inserting it as
// synthetic when absent, and updates the earliest emergency contact in place,
// inserting one as synthetic when absent and any field is set. It never deletes.
func (s *Store) UpdateDetails(ctx context.Context, c customers.Customer) (bool, error) {
	if err := customers.Validate(c); err != nil {
		return false, err
	}
	id, ok := uuidBytes(c.ID)
	if !ok {
		return false, customers.ErrInvalidCustomer
	}
	tenant, ok := uuidBytes(c.TenantID)
	if !ok {
		return false, customers.ErrInvalidCustomer
	}

	var dobArg any
	if !c.DateOfBirth.IsZero() {
		dobArg = c.DateOfBirth
	}
	allowEmail, allowSMS := channelFlags(c.ContactPrefs)
	updated := false

	err := tenancy.WithTenant(ctx, s.pool, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateClientSQL,
			id, tenant, c.LegalName, nilIfEmpty(c.PreferredName), nilIfEmpty(c.Pronouns),
			dobArg, nilIfEmpty(c.Phone), nilIfEmpty(c.Email),
			nilIfEmpty(c.AddressLine1), nilIfEmpty(c.AddressLine2),
			nilIfEmpty(c.City), nilIfEmpty(c.Region), nilIfEmpty(c.PostalCode),
			c.UpdatedAt,
			nilIfEmpty(c.GivenName), nilIfEmpty(c.MiddleName), nilIfEmpty(c.FamilyName), nilIfEmpty(c.Suffix),
		)
		if err != nil {
			return dbError("update client record", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		updated = true

		tag, err = tx.Exec(ctx, updatePrefsSQL,
			id, tenant, allowEmail, allowSMS, c.ContactPrefs.AllowVoicemail, c.UpdatedAt,
		)
		if err != nil {
			return dbError("update contact prefs", err)
		}
		if tag.RowsAffected() == 0 {
			if _, err := tx.Exec(ctx, insertPrefsSQL,
				id, tenant, allowEmail, allowSMS, c.ContactPrefs.AllowVoicemail,
			); err != nil {
				return dbError("insert contact prefs", err)
			}
		}

		ec := c.EmergencyContact
		tag, err = tx.Exec(ctx, updateContactSQL,
			id, tenant, nilIfEmpty(ec.Name), nilIfEmpty(ec.Relationship), nilIfEmpty(ec.Phone),
			c.UpdatedAt,
		)
		if err != nil {
			return dbError("update emergency contact", err)
		}
		if tag.RowsAffected() == 0 && (ec.Name != "" || ec.Relationship != "" || ec.Phone != "") {
			if _, err := tx.Exec(ctx, insertContactSQL,
				id, tenant, nilIfEmpty(ec.Name), nilIfEmpty(ec.Relationship), nilIfEmpty(ec.Phone),
			); err != nil {
				return dbError("insert emergency contact", err)
			}
		}
		return nil
	})
	if err != nil {
		return false, finalError("update client record", err)
	}
	return updated, nil
}

// SetStatus moves customerID from status from to status to in tenantID. It runs
// one UPDATE that sets status to to, archived_at to at when to is archived and
// NULL otherwise, and updated_at to at, where the id and tenant_id match and the
// current status is from. One row updated returns true; zero returns false. A
// tenantID or customerID that is not a uuid returns false without touching the
// database.
func (s *Store) SetStatus(ctx context.Context, tenantID, customerID string, from, to customers.Status, at time.Time) (bool, error) {
	id, ok := uuidBytes(customerID)
	if !ok {
		return false, nil
	}
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return false, nil
	}

	var archivedArg any
	if to == customers.StatusArchived {
		archivedArg = at.UTC()
	}
	updated := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateStatusSQL,
			id, tenant, string(from), string(to), archivedArg, at.UTC(),
		)
		if err != nil {
			return dbError("update client status", err)
		}
		if tag.RowsAffected() > 0 {
			updated = true
		}
		return nil
	})
	if err != nil {
		return false, finalError("update client status", err)
	}
	return updated, nil
}

// uuidBytes parses a uuid string in the canonical 8-4-4-4-12 form, either
// case, into its 16 bytes. Any other spelling is refused.
func uuidBytes(s string) ([16]byte, bool) {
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
	if digits != 32 {
		return [16]byte{}, false
	}
	return b, true
}

// hexDigit returns the value of a hexadecimal digit, either case.
func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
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

// timeFromNull reads a NULL date back as the zero time.
func timeFromNull(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

const (
	eraseClientSQL = `UPDATE clients
		SET legal_name = '', preferred_name = NULL, pronouns = NULL,
			given_name = NULL, middle_name = NULL, family_name = NULL, suffix = NULL,
			date_of_birth = NULL, phone = NULL, email = NULL,
			address_line1 = NULL, address_line2 = NULL, city = NULL, region = NULL, postal_code = NULL,
			status = 'archived', archived_at = COALESCE(archived_at, $3), erased_at = $3, updated_at = $3
		WHERE id = $1 AND tenant_id = $2 AND erased_at IS NULL`

	erasePrefsSQL = `UPDATE client_contact_prefs
		SET allow_email = false, allow_sms = false, allow_voicemail = false, updated_at = $3
		WHERE client_id = $1 AND tenant_id = $2`

	eraseContactsSQL = `UPDATE client_emergency_contacts
		SET name = NULL, relationship = NULL, phone = NULL, updated_at = $3
		WHERE client_id = $1 AND tenant_id = $2`
)

var _ custsvc.EraseStore = (*Store)(nil)

// Erase implements custsvc.EraseStore. In one tenant transaction it blanks
// every personal field of the customer row (legal_name, which is NOT NULL,
// to the empty string; the rest to NULL), sets the status archived, keeps an
// existing archived_at, and sets erased_at and updated_at to at; then sets
// every consent flag false and blanks every emergency contact. Rows are
// changed, never deleted. It reports false when no unerased customer matched.
func (s *Store) Erase(ctx context.Context, tenantID, customerID string, at time.Time) (bool, error) {
	id, ok := uuidBytes(customerID)
	if !ok {
		return false, nil
	}
	tenant, ok := uuidBytes(tenantID)
	if !ok {
		return false, nil
	}
	erased := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, eraseClientSQL, id, tenant, at.UTC())
		if err != nil {
			return dbError("erase client record", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, erasePrefsSQL, id, tenant, at.UTC()); err != nil {
			return dbError("erase contact prefs", err)
		}
		if _, err := tx.Exec(ctx, eraseContactsSQL, id, tenant, at.UTC()); err != nil {
			return dbError("erase emergency contacts", err)
		}
		erased = true
		return nil
	})
	if err != nil {
		return false, finalError("erase client record", err)
	}
	return erased, nil
}
