package proppg

import (
	"context"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// residentGone tells why a resident update changed nothing: erased
// (ErrConflict) or not the tenant's (ErrNotFound).
func residentGone(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	var erased bool
	err := tx.QueryRow(ctx, `SELECT erased_at IS NOT NULL FROM property_residents WHERE id = $1::uuid AND tenant_id = $2::uuid`,
		id, tenantID).Scan(&erased)
	if err != nil {
		return one(err)
	}
	if erased {
		return propsvc.ErrConflict
	}
	return propsvc.ErrNotFound
}

// EraseResident implements propsvc.Store, in one transaction. The
// tombstone values come from the model's constants, never from the old row.
func (s *Store) EraseResident(ctx context.Context, tenantID string, e propsvc.Erasure) error {
	r := e.Resident
	if r.TenantID != tenantID || r.ErasedAt == nil || r.Validate() != nil || !uuidsOK(append(append(append([]string{r.ID},
		e.DocumentIDs...), e.MediaIDs...), e.RequestIDs...)...) {
		return ErrInvalid
	}
	at := e.At.UTC()
	return s.tx(ctx, tenantID, "erase resident", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_residents SET first_name = $3, last_name = $4, email = '', phone = '',
			email_ok = false, sms_ok = false, archived_at = COALESCE(archived_at, $5), erased_at = $5
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND erased_at IS NULL`,
			r.ID, tenantID, property.ErasedFirstName, property.ErasedLastName, at)
		if err != nil {
			return classify(err)
		}
		if tag.RowsAffected() == 0 {
			return residentGone(ctx, tx, tenantID, r.ID)
		}
		for _, id := range e.DocumentIDs {
			if _, err := tx.Exec(ctx, `UPDATE property_documents SET title = $3, sha256 = '', content_enc = NULL, erased_at = $4
				WHERE id = $1::uuid AND tenant_id = $2::uuid AND erased_at IS NULL`, id, tenantID, property.ErasedTitle, at); err != nil {
				return classify(err)
			}
		}
		for _, id := range e.MediaIDs {
			if _, err := tx.Exec(ctx, `UPDATE property_request_media SET erased_at = $3
				WHERE id = $1::uuid AND tenant_id = $2::uuid AND erased_at IS NULL AND upload_id IS NOT NULL`, id, tenantID, at); err != nil {
				return classify(err)
			}
		}
		for _, id := range e.RequestIDs {
			tag, err := tx.Exec(ctx, `UPDATE property_requests SET details = ''
				WHERE id = $1::uuid AND tenant_id = $2::uuid AND resident_id = $3::uuid`, id, tenantID, r.ID)
			if err != nil {
				return classify(err)
			}
			if tag.RowsAffected() == 0 {
				return propsvc.ErrNotFound
			}
		}
		return nil
	})
}
