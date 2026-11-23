package tasks

import (
	"time"

	"newmill-platform/internal/ids"
)

// Vendor is an outside company the administrator approved to do work. P0:
// business contact details only. An archived vendor stays on old items but
// takes no new ones. Trade is one of the registered categories, or "".
type Vendor struct {
	ID        string // uuid
	TenantID  string // uuid
	Name      string // 1 to 120 characters
	Trade     string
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
	case v.Trade != "" && !ValidCategory(v.Trade):
		return fieldErr("trade")
	case v.Phone != "" && !e164RE.MatchString(v.Phone):
		return fieldErr("phone")
	case v.Email != "" && !email(v.Email):
		return fieldErr("email")
	case !v.Synthetic:
		return fieldErr("synthetic")
	case v.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}
