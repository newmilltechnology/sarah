package property

import (
	"strings"
	"time"

	"newmill-platform/internal/ids"
)

// Vendor is an outside company the administrator approved for repairs. P0:
// business contact details only. Archived vendors stay on old requests but
// take no new ones.
type Vendor struct {
	ID        string // uuid
	TenantID  string // uuid of the customer business
	Name      string // 1 to 120 characters
	Trade     Category
	Phone     string // E.164, may be empty
	Email     string // may be empty
	Archived  bool
	Synthetic bool
	CreatedAt time.Time
}

// Validate checks v. Its error names the field, never its value.
func (v Vendor) Validate() error {
	switch {
	case !ids.IsUUID(v.ID):
		return fieldErr("id")
	case !ids.IsUUID(v.TenantID):
		return fieldErr("tenant_id")
	case !text(v.Name, 1, 120):
		return fieldErr("name")
	case !v.Trade.valid():
		return fieldErr("trade")
	case v.Phone != "" && !e164.MatchString(v.Phone):
		return fieldErr("phone")
	case v.Email != "" && (!text(v.Email, 3, 254) || strings.Count(v.Email, "@") != 1 || strings.ContainsAny(v.Email, " ")):
		return fieldErr("email")
	case !v.Synthetic:
		return fieldErr("synthetic")
	case v.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}
