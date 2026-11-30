package portal

import (
	"errors"

	"newmill-platform/internal/fieldcrypt"
)

// RequesterNameAAD binds a sealed requester name to its tenant and request.
func RequesterNameAAD(tenantID, requestID string) []byte {
	return []byte("portal_booking_requests.requester_name_enc:" + tenantID + ":" + requestID)
}

// RequesterContactAAD binds a sealed requester contact to its tenant and
// request.
func RequesterContactAAD(tenantID, requestID string) []byte {
	return []byte("portal_booking_requests.requester_contact_enc:" + tenantID + ":" + requestID)
}

var errSeal = errors.New("portal: sealing failed")

// SealRequester seals a request's name and contact with the field key.
func SealRequester(key []byte, b BookingRequest) (name, contact []byte, err error) {
	name, err = fieldcrypt.Seal(key, []byte(b.RequesterName), RequesterNameAAD(b.TenantID, b.ID))
	if err != nil {
		return nil, nil, errSeal
	}
	contact, err = fieldcrypt.Seal(key, []byte(b.RequesterContact), RequesterContactAAD(b.TenantID, b.ID))
	if err != nil {
		return nil, nil, errSeal
	}
	return name, contact, nil
}

// OpenRequester opens a name and contact sealed by SealRequester into b.
func OpenRequester(key, name, contact []byte, b *BookingRequest) error {
	n, err := fieldcrypt.Open(key, name, RequesterNameAAD(b.TenantID, b.ID))
	if err != nil {
		return errSeal
	}
	c, err := fieldcrypt.Open(key, contact, RequesterContactAAD(b.TenantID, b.ID))
	if err != nil {
		return errSeal
	}
	b.RequesterName, b.RequesterContact = string(n), string(c)
	return nil
}
