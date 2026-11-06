// Package clientpg implements clientsvc.Store on PostgreSQL over the Client
// Record module's clients, client_contact_prefs and client_emergency_contacts
// tables.
//
// Every read runs inside tenancy.WithTenant, so row level security scopes the
// transaction to the tenant; no value is ever formatted into SQL and every
// value is bound as a parameter. A missing client, a missing contact prefs row
// and a missing emergency contact are not errors: they mean no channels, no
// voicemail and an empty emergency contact. Any other database failure is
// returned wrapped in a fixed message that carries no row value.
//
// Insert accepts only synthetic records that pass clientrecord.Validate and
// writes them in one tenant transaction: the client row, its contact prefs row
// and its emergency contact when any field of it is set. All three rows carry
// synthetic = true.
package clientpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("clientpg: missing pool")

// Store is a clientsvc.Store backed by the Client Record module's tables.
type Store struct {
	pool tenancy.Pool
}

var _ clientsvc.Store = (*Store)(nil)

// New returns a Store over pool. It refuses a nil pool before any use.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

const (
	clientSelectSQL = `SELECT id::text, tenant_id::text, legal_name, preferred_name, pronouns,
		date_of_birth, phone, email, address_line1, address_line2, city, region, postal_code,
		status, archived_at, synthetic, created_at, updated_at
		FROM clients
		WHERE id = $1`

	prefsSelectSQL = `SELECT allow_email, allow_sms, allow_voicemail
		FROM client_contact_prefs
		WHERE client_id = $1`

	contactSelectSQL = `SELECT name, relationship, phone
		FROM client_emergency_contacts
		WHERE client_id = $1
		ORDER BY created_at, id
		LIMIT 1`

	insertClientSQL = `INSERT INTO clients
		(id, tenant_id, legal_name, preferred_name, pronouns, date_of_birth, phone, email,
		 address_line1, address_line2, city, region, postal_code, status, archived_at,
		 synthetic, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, true, $16, $17)`

	insertPrefsSQL = `INSERT INTO client_contact_prefs
		(client_id, tenant_id, allow_email, allow_sms, allow_voicemail, synthetic)
		VALUES ($1, $2, $3, $4, $5, true)`

	insertContactSQL = `INSERT INTO client_emergency_contacts
		(client_id, tenant_id, name, relationship, phone, synthetic)
		VALUES ($1, $2, $3, $4, $5, true)`
)

// Get implements clientsvc.Store. It returns the client row and whether it was
// found. A clientID that is not a uuid returns not found without touching the
// database. pgx.ErrNoRows for the client row is not found, and ErrNoRows for a
// missing prefs row or emergency contact is an absent value, not an error.
func (s *Store) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	id, ok := uuidBytes(clientID)
	if !ok {
		return clientrecord.Client{}, false, nil
	}

	var c clientrecord.Client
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
		)
		err := tx.QueryRow(ctx, clientSelectSQL, id).Scan(
			&idText, &tenantText, &legalName, &preferred, &pronouns, &dob,
			&phone, &email, &address1, &address2, &city, &region, &postal,
			&status, &archivedAt, &synthetic, &createdAt, &updatedAt,
		)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return fmt.Errorf("clientpg: read client record: %w", err)
		}

		c = clientrecord.Client{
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
			Status:        clientrecord.Status(status),
			CreatedAt:     createdAt,
			UpdatedAt:     updatedAt,
			ArchivedAt:    archivedAt,
			Synthetic:     synthetic,
		}

		var allowEmail, allowSMS, allowVoicemail bool
		err = tx.QueryRow(ctx, prefsSelectSQL, id).Scan(&allowEmail, &allowSMS, &allowVoicemail)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No prefs row: no channels and no voicemail.
		case err != nil:
			return fmt.Errorf("clientpg: read contact prefs: %w", err)
		default:
			channels := make([]clientapi.Channel, 0, 2)
			if allowEmail {
				channels = append(channels, clientapi.ChannelEmail)
			}
			if allowSMS {
				channels = append(channels, clientapi.ChannelSMS)
			}
			c.ContactPrefs = clientrecord.ContactPrefs{
				Channels:       channels,
				AllowVoicemail: allowVoicemail,
			}
		}

		var name, relationship, contactPhone *string
		err = tx.QueryRow(ctx, contactSelectSQL, id).Scan(&name, &relationship, &contactPhone)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No emergency contact: the zero value.
		case err != nil:
			return fmt.Errorf("clientpg: read emergency contact: %w", err)
		default:
			c.EmergencyContact = clientrecord.EmergencyContact{
				Name:         textFromNull(name),
				Relationship: textFromNull(relationship),
				Phone:        textFromNull(contactPhone),
			}
		}

		found = true
		return nil
	})
	if err != nil {
		return clientrecord.Client{}, false, err
	}
	return c, found, nil
}

// Insert writes a synthetic client record for seeding and later write paths.
// It refuses a record that is not synthetic or that fails clientrecord.Validate
// before touching the database. Then, in one tenant transaction, it inserts the
// client row, its contact prefs row and its emergency contact when any field of
// that contact is set, each row carrying synthetic = true.
func (s *Store) Insert(ctx context.Context, c clientrecord.Client) error {
	if err := clientrecord.Validate(c); err != nil {
		return err
	}
	id, ok := uuidBytes(c.ID)
	if !ok {
		return clientrecord.ErrInvalidClient
	}
	tenant, ok := uuidBytes(c.TenantID)
	if !ok {
		return clientrecord.ErrInvalidClient
	}

	var dobArg any
	if !c.DateOfBirth.IsZero() {
		dobArg = c.DateOfBirth
	}
	var archivedArg any
	if c.ArchivedAt != nil {
		archivedArg = *c.ArchivedAt
	}

	return tenancy.WithTenant(ctx, s.pool, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertClientSQL,
			id, tenant, c.LegalName, nilIfEmpty(c.PreferredName), nilIfEmpty(c.Pronouns),
			dobArg, nilIfEmpty(c.Phone), nilIfEmpty(c.Email),
			nilIfEmpty(c.AddressLine1), nilIfEmpty(c.AddressLine2),
			nilIfEmpty(c.City), nilIfEmpty(c.Region), nilIfEmpty(c.PostalCode),
			string(c.Status), archivedArg, c.CreatedAt, c.UpdatedAt,
		); err != nil {
			return fmt.Errorf("clientpg: insert client record: %w", err)
		}

		var allowEmail, allowSMS bool
		for _, ch := range c.ContactPrefs.Channels {
			switch ch {
			case clientapi.ChannelEmail:
				allowEmail = true
			case clientapi.ChannelSMS:
				allowSMS = true
			}
		}
		if _, err := tx.Exec(ctx, insertPrefsSQL,
			id, tenant, allowEmail, allowSMS, c.ContactPrefs.AllowVoicemail,
		); err != nil {
			return fmt.Errorf("clientpg: insert contact prefs: %w", err)
		}

		ec := c.EmergencyContact
		if ec.Name != "" || ec.Relationship != "" || ec.Phone != "" {
			if _, err := tx.Exec(ctx, insertContactSQL,
				id, tenant, nilIfEmpty(ec.Name), nilIfEmpty(ec.Relationship), nilIfEmpty(ec.Phone),
			); err != nil {
				return fmt.Errorf("clientpg: insert emergency contact: %w", err)
			}
		}
		return nil
	})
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
