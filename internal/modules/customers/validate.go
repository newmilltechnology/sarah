package customers

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidCustomer is the error every Validate failure reports; test for it with
// errors.Is. A validation error names the offending field and never its value,
// so it is safe to log and safe to return to a caller.
var ErrInvalidCustomer = errors.New("customers: invalid client record")

// uuidSegments are the hex group lengths of the canonical 8-4-4-4-12 uuid form.
var uuidSegments = [...]int{8, 4, 4, 4, 12}

// hexVal returns the value of the hexadecimal digit b, or -1 when b is not a
// hexadecimal digit. Both cases of a-f are accepted.
func hexVal(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	default:
		return -1
	}
}

// isUUID reports whether s is a well-formed uuid string in the canonical
// 8-4-4-4-12 form: 32 hexadecimal digits, either case, in five hyphen-separated
// groups of 8, 4, 4, 4 and 12. Braces, a urn:uuid prefix, the hyphenless form
// and any other spelling are refused. No version or variant bit is checked: this
// is the shape a uuid has, whatever version produced it.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	pos := 0
	for group, seg := range uuidSegments {
		if group > 0 {
			if s[pos] != '-' {
				return false
			}
			pos++
		}
		for end := pos + seg; pos < end; pos++ {
			if hexVal(s[pos]) < 0 {
				return false
			}
		}
	}
	return true
}

// fieldErr names the bad field and why it is bad. It never takes the field's
// value, so no value can ride into a log or a caller-facing error.
func fieldErr(field, why string) error {
	return fmt.Errorf("%w: field %s: %s", ErrInvalidCustomer, field, why)
}

// Validate reports whether the customer record is well formed, or an error naming
// the first bad field and why. The error never carries a field value: a rejected
// email or name is never repeated back.
//
// The checks are: id and tenant_id are well-formed uuids; legal_name is not
// empty; email, when set, holds exactly one "@"; and synthetic is true.
//
// Synthetic must be true in this version: per the Synthetic-Data Rule v1 every
// record created or held now is invented, so a record that did not come from the
// synthetic fixtures fails here with field "synthetic". The rule has a version
// and an amendment path, and when real records are admitted this check is
// replaced by the review that amendment requires; until then, no record with
// synthetic false is accepted.
func Validate(c Customer) error {
	if !isUUID(c.ID) {
		return fieldErr("id", "must be a uuid")
	}
	if !isUUID(c.TenantID) {
		return fieldErr("tenant_id", "must be a uuid")
	}
	if c.LegalName == "" {
		return fieldErr("legal_name", "must not be empty")
	}
	if c.Email != "" && strings.Count(c.Email, "@") != 1 {
		return fieldErr("email", "must hold exactly one @")
	}
	if !c.Synthetic {
		return fieldErr("synthetic", "must be true in this version (Synthetic-Data Rule v1)")
	}
	return nil
}
