package property

import (
	"regexp"
	"strings"
	"time"

	"newmill-platform/internal/ids"
)

// Resident is a person who rents, or lives in, a unit. P1: personal data.
// The address fields are used only by the notify gateway, and only on a
// channel the resident agreed to.
type Resident struct {
	ID        string // uuid
	TenantID  string // uuid of the customer business
	FirstName string
	LastName  string
	Email     string // may be empty
	Phone     string // E.164, such as +15555550123; may be empty
	EmailOK   bool   // agreed to email
	SMSOK     bool   // agreed to SMS
	Archived  bool
	Synthetic bool
	CreatedAt time.Time
	ErasedAt  *time.Time // set when the personal data was erased
}

// The tombstone an erased resident's personal fields are overwritten with:
// fixed values, never derived from the old ones.
const (
	ErasedFirstName = "Former"
	ErasedLastName  = "resident"
)

// Erase returns r with every personal field overwritten by the tombstone,
// archived, and erased at at.
func (r Resident) Erase(at time.Time) Resident {
	r.FirstName, r.LastName, r.Email, r.Phone = ErasedFirstName, ErasedLastName, "", ""
	r.EmailOK, r.SMSOK, r.Archived, r.ErasedAt = false, false, true, &at
	return r
}

var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// Validate checks r. Its error names the field, never its value. Agreement
// to a channel needs an address on it.
func (r Resident) Validate() error {
	switch {
	case !ids.IsUUID(r.ID):
		return fieldErr("id")
	case !ids.IsUUID(r.TenantID):
		return fieldErr("tenant_id")
	case !text(r.FirstName, 1, 80):
		return fieldErr("first_name")
	case !text(r.LastName, 1, 80):
		return fieldErr("last_name")
	case r.Email != "" && (!text(r.Email, 3, 254) || strings.Count(r.Email, "@") != 1 || strings.ContainsAny(r.Email, " ")):
		return fieldErr("email")
	case r.Phone != "" && !e164.MatchString(r.Phone):
		return fieldErr("phone")
	case r.EmailOK && r.Email == "":
		return fieldErr("email_ok")
	case r.SMSOK && r.Phone == "":
		return fieldErr("sms_ok")
	case !r.Synthetic:
		return fieldErr("synthetic")
	case r.CreatedAt.IsZero():
		return fieldErr("created_at")
	case r.ErasedAt != nil && !r.tombstoned():
		return fieldErr("erased_at")
	}
	return nil
}

// tombstoned reports whether every personal field holds the tombstone.
func (r Resident) tombstoned() bool {
	return r.FirstName == ErasedFirstName && r.LastName == ErasedLastName && r.Email == "" && r.Phone == "" &&
		!r.EmailOK && !r.SMSOK && r.Archived
}
