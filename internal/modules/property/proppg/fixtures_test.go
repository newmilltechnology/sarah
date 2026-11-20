package proppg

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
)

var synthNow = time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func synthProperty(tenant, id string) property.Property {
	return property.Property{ID: id, TenantID: tenant, Name: "SYNTH Mill Court", Street: "1 Example Way",
		City: "Testville", Region: "ZZ", PostalCode: "00000", Kind: property.Residential, Synthetic: true, CreatedAt: synthNow}
}

func synthUnit(tenant, propertyID, id, label string) property.Unit {
	return property.Unit{ID: id, TenantID: tenant, PropertyID: propertyID, Label: label, Bedrooms: 2, Bathrooms: 1,
		HalfBaths: 1, SquareFeet: 900, MarketRent: payments.Dollars(150000), Status: property.Vacant, Synthetic: true, CreatedAt: synthNow}
}

func synthResident(tenant, id, first string) property.Resident {
	return property.Resident{ID: id, TenantID: tenant, FirstName: first, LastName: "Example",
		Email: "synth-res@example.com", Phone: "+12025550101", EmailOK: true, SMSOK: true, Synthetic: true, CreatedAt: synthNow}
}

func synthLease(tenant, unitID, id string, residents ...string) property.Lease {
	return property.Lease{ID: id, TenantID: tenant, UnitID: unitID, ResidentIDs: residents, Start: day(2026, 9, 15),
		Rent: payments.Dollars(150000), Deposit: payments.Dollars(150000), DueDay: 1, Status: property.Draft,
		Synthetic: true, CreatedAt: synthNow}
}

func synthDocument(tenant, ownerID, id string, content []byte) property.Document {
	sum := sha256.Sum256(content)
	return property.Document{ID: id, TenantID: tenant, OwnerType: property.OwnerLease, OwnerID: ownerID,
		Title: "SYNTH lease", Kind: property.LeaseDoc, ContentType: "text/plain", Size: int64(len(content)),
		SHA256: hex.EncodeToString(sum[:]), Synthetic: true, CreatedAt: synthNow}
}
