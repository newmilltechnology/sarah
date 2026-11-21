package proppg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const propertyCols = `id::text, tenant_id::text, name, street, city, region, postal_code, kind,
	archived_at IS NOT NULL, synthetic, created_at`

func scanProperty(row scanner) (property.Property, error) {
	var p property.Property
	var kind string
	if err := row.Scan(&p.ID, &p.TenantID, &p.Name, &p.Street, &p.City, &p.Region, &p.PostalCode, &kind,
		&p.Archived, &p.Synthetic, &p.CreatedAt); err != nil {
		return property.Property{}, err
	}
	p.Kind, p.CreatedAt = property.Kind(kind), p.CreatedAt.UTC()
	return p, nil
}

// InsertProperty implements propsvc.Store.
func (s *Store) InsertProperty(ctx context.Context, p property.Property, by string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	var archived any
	if p.Archived {
		archived = p.CreatedAt.UTC()
	}
	return s.tx(ctx, p.TenantID, "insert property", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO properties
			(id, tenant_id, name, street, city, region, postal_code, kind, archived_at, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10::uuid, $11, $12)`,
			p.ID, p.TenantID, p.Name, p.Street, p.City, p.Region, p.PostalCode, string(p.Kind), archived,
			nullable(by), p.Synthetic, p.CreatedAt.UTC())
		return classify(err)
	})
}

// UpdateProperty implements propsvc.Store. Archiving stamps the time once;
// un-archiving clears it.
func (s *Store) UpdateProperty(ctx context.Context, p property.Property) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, p.TenantID, "update property", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE properties SET name = $3, street = $4, city = $5, region = $6, postal_code = $7, kind = $8,
			archived_at = CASE WHEN $9 THEN COALESCE(archived_at, $10) ELSE NULL END
			WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			p.ID, p.TenantID, p.Name, p.Street, p.City, p.Region, p.PostalCode, string(p.Kind), p.Archived, time.Now().UTC())
		if err == nil && tag.RowsAffected() == 0 {
			return propsvc.ErrNotFound
		}
		return err
	})
}

// GetProperty implements propsvc.Store.
func (s *Store) GetProperty(ctx context.Context, tenantID, id string) (property.Property, error) {
	if !uuidsOK(id) {
		return property.Property{}, ErrInvalid
	}
	var p property.Property
	err := s.tx(ctx, tenantID, "get property", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scanProperty(tx.QueryRow(ctx, `SELECT `+propertyCols+` FROM properties WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return p, err
}

// ListProperties implements propsvc.Store, by name.
func (s *Store) ListProperties(ctx context.Context, tenantID string) ([]property.Property, error) {
	var out []property.Property
	err := s.tx(ctx, tenantID, "list properties", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+propertyCols+` FROM properties WHERE tenant_id = $1::uuid ORDER BY name, id`, tenantID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanProperty)
		return err
	})
	return out, err
}

const unitCols = `id::text, tenant_id::text, property_id::text, label, bedrooms, bathrooms, half_baths, square_feet,
	market_rent_cents, currency, status, synthetic, created_at`

func scanUnit(row scanner) (property.Unit, error) {
	var u property.Unit
	var status string
	if err := row.Scan(&u.ID, &u.TenantID, &u.PropertyID, &u.Label, &u.Bedrooms, &u.Bathrooms, &u.HalfBaths, &u.SquareFeet,
		&u.MarketRent.Cents, &u.MarketRent.Currency, &status, &u.Synthetic, &u.CreatedAt); err != nil {
		return property.Unit{}, err
	}
	u.Status, u.CreatedAt = property.UnitStatus(status), u.CreatedAt.UTC()
	return u, nil
}

// InsertUnit implements propsvc.Store.
func (s *Store) InsertUnit(ctx context.Context, u property.Unit, by string) error {
	if err := u.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	return s.tx(ctx, u.TenantID, "insert unit", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_units
			(id, tenant_id, property_id, label, bedrooms, bathrooms, half_baths, square_feet, market_rent_cents, currency,
			 status, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12::uuid, $13, $14)`,
			u.ID, u.TenantID, u.PropertyID, u.Label, u.Bedrooms, u.Bathrooms, u.HalfBaths, u.SquareFeet,
			u.MarketRent.Cents, u.MarketRent.Currency, string(u.Status), nullable(by), u.Synthetic, u.CreatedAt.UTC())
		return classify(err)
	})
}

// UpdateUnit implements propsvc.Store.
func (s *Store) UpdateUnit(ctx context.Context, u property.Unit) error {
	if err := u.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, u.TenantID, "update unit", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_units SET label = $3, bedrooms = $4, bathrooms = $5, half_baths = $6,
			square_feet = $7, market_rent_cents = $8, currency = $9, status = $10
			WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			u.ID, u.TenantID, u.Label, u.Bedrooms, u.Bathrooms, u.HalfBaths, u.SquareFeet, u.MarketRent.Cents,
			u.MarketRent.Currency, string(u.Status))
		if err != nil {
			return classify(err)
		}
		if tag.RowsAffected() == 0 {
			return propsvc.ErrNotFound
		}
		return nil
	})
}

// GetUnit implements propsvc.Store.
func (s *Store) GetUnit(ctx context.Context, tenantID, id string) (property.Unit, error) {
	if !uuidsOK(id) {
		return property.Unit{}, ErrInvalid
	}
	var u property.Unit
	err := s.tx(ctx, tenantID, "get unit", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		u, err = scanUnit(tx.QueryRow(ctx, `SELECT `+unitCols+` FROM property_units WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return u, err
}

// ListUnits implements propsvc.Store, by label.
func (s *Store) ListUnits(ctx context.Context, tenantID, propertyID string) ([]property.Unit, error) {
	if !uuidsOK(propertyID) {
		return nil, ErrInvalid
	}
	var out []property.Unit
	err := s.tx(ctx, tenantID, "list units", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+unitCols+` FROM property_units WHERE tenant_id = $1::uuid AND property_id = $2::uuid ORDER BY label, id`, tenantID, propertyID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanUnit)
		return err
	})
	return out, err
}

const residentCols = `id::text, tenant_id::text, first_name, last_name, email, phone, email_ok, sms_ok,
	archived_at IS NOT NULL, synthetic, created_at, erased_at`

func scanResident(row scanner) (property.Resident, error) {
	var r property.Resident
	if err := row.Scan(&r.ID, &r.TenantID, &r.FirstName, &r.LastName, &r.Email, &r.Phone, &r.EmailOK, &r.SMSOK,
		&r.Archived, &r.Synthetic, &r.CreatedAt, &r.ErasedAt); err != nil {
		return property.Resident{}, err
	}
	r.CreatedAt = r.CreatedAt.UTC()
	if r.ErasedAt != nil {
		at := r.ErasedAt.UTC()
		r.ErasedAt = &at
	}
	return r, nil
}

// InsertResident implements propsvc.Store.
func (s *Store) InsertResident(ctx context.Context, r property.Resident, by string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	var archived any
	if r.Archived {
		archived = r.CreatedAt.UTC()
	}
	return s.tx(ctx, r.TenantID, "insert resident", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_residents
			(id, tenant_id, first_name, last_name, email, phone, email_ok, sms_ok, archived_at, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10::uuid, $11, $12)`,
			r.ID, r.TenantID, r.FirstName, r.LastName, r.Email, r.Phone, r.EmailOK, r.SMSOK, archived,
			nullable(by), r.Synthetic, r.CreatedAt.UTC())
		return classify(err)
	})
}

// UpdateResident implements propsvc.Store.
func (s *Store) UpdateResident(ctx context.Context, r property.Resident) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.ErasedAt != nil {
		return propsvc.ErrConflict
	}
	return s.tx(ctx, r.TenantID, "update resident", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_residents SET first_name = $3, last_name = $4, email = $5, phone = $6,
			email_ok = $7, sms_ok = $8, archived_at = CASE WHEN $9 THEN COALESCE(archived_at, $10) ELSE NULL END
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND erased_at IS NULL`,
			r.ID, r.TenantID, r.FirstName, r.LastName, r.Email, r.Phone, r.EmailOK, r.SMSOK, r.Archived, time.Now().UTC())
		if err == nil && tag.RowsAffected() == 0 {
			return residentGone(ctx, tx, r.TenantID, r.ID)
		}
		return err
	})
}

// GetResident implements propsvc.Store.
func (s *Store) GetResident(ctx context.Context, tenantID, id string) (property.Resident, error) {
	if !uuidsOK(id) {
		return property.Resident{}, ErrInvalid
	}
	var r property.Resident
	err := s.tx(ctx, tenantID, "get resident", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanResident(tx.QueryRow(ctx, `SELECT `+residentCols+` FROM property_residents WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return r, err
}

// ListResidents implements propsvc.Store, by last then first name.
func (s *Store) ListResidents(ctx context.Context, tenantID string) ([]property.Resident, error) {
	var out []property.Resident
	err := s.tx(ctx, tenantID, "list residents", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+residentCols+` FROM property_residents WHERE tenant_id = $1::uuid ORDER BY last_name, first_name, id`, tenantID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanResident)
		return err
	})
	return out, err
}
