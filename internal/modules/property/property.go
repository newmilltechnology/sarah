package property

import (
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
)

// Kind is what a property is let for.
type Kind string

// The kinds of property.
const (
	Residential Kind = "residential"
	Commercial  Kind = "commercial"
)

func (k Kind) valid() bool { return k == Residential || k == Commercial }

// Property is a building or lot the customer business manages. It is
// business data (P0): no person is named in it.
type Property struct {
	ID         string // uuid
	TenantID   string // uuid of the customer business
	Name       string
	Street     string
	City       string
	Region     string // state or province, may be empty
	PostalCode string // may be empty
	Kind       Kind
	Archived   bool
	Synthetic  bool
	CreatedAt  time.Time
}

// Validate checks p. Its error names the field, never its value.
func (p Property) Validate() error {
	switch {
	case !ids.IsUUID(p.ID):
		return fieldErr("id")
	case !ids.IsUUID(p.TenantID):
		return fieldErr("tenant_id")
	case !text(p.Name, 1, 120):
		return fieldErr("name")
	case !text(p.Street, 1, 200):
		return fieldErr("street")
	case !text(p.City, 1, 100):
		return fieldErr("city")
	case !text(p.Region, 0, 50):
		return fieldErr("region")
	case !text(p.PostalCode, 0, 20):
		return fieldErr("postal_code")
	case !p.Kind.valid():
		return fieldErr("kind")
	case !p.Synthetic:
		return fieldErr("synthetic")
	case p.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// UnitStatus is whether a unit can be let.
type UnitStatus string

// The statuses of a unit. Occupied is set by the lease service when a lease
// starts, and vacant when it ends.
const (
	Vacant   UnitStatus = "vacant"
	Occupied UnitStatus = "occupied"
	Offline  UnitStatus = "offline" // not to be let, such as during repairs
)

func (s UnitStatus) valid() bool { return s == Vacant || s == Occupied || s == Offline }

// MaxRentCents is the largest monthly rent or market rent: USD 100,000.00.
const MaxRentCents = 10000000

// Unit is one lettable space of a property. P0.
type Unit struct {
	ID         string // uuid
	TenantID   string // uuid
	PropertyID string // uuid
	Label      string // such as "2B"
	Bedrooms   int    // 0 to 20
	Bathrooms  int    // full bathrooms, 0 to 20
	HalfBaths  int    // 0 to 10
	SquareFeet int    // 0 (unknown) to 1,000,000
	MarketRent payments.Money
	Status     UnitStatus
	Synthetic  bool
	CreatedAt  time.Time
}

// Validate checks u. Its error names the field, never its value.
func (u Unit) Validate() error {
	switch {
	case !ids.IsUUID(u.ID):
		return fieldErr("id")
	case !ids.IsUUID(u.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(u.PropertyID):
		return fieldErr("property_id")
	case !text(u.Label, 1, 40):
		return fieldErr("label")
	case u.Bedrooms < 0 || u.Bedrooms > 20:
		return fieldErr("bedrooms")
	case u.Bathrooms < 0 || u.Bathrooms > 20:
		return fieldErr("bathrooms")
	case u.HalfBaths < 0 || u.HalfBaths > 10:
		return fieldErr("half_baths")
	case u.SquareFeet < 0 || u.SquareFeet > 1000000:
		return fieldErr("square_feet")
	case u.MarketRent.Currency != payments.USD || u.MarketRent.Cents < 0 || u.MarketRent.Cents > MaxRentCents:
		return fieldErr("market_rent")
	case !u.Status.valid():
		return fieldErr("status")
	case !u.Synthetic:
		return fieldErr("synthetic")
	case u.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}
