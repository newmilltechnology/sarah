package property

import "newmill-platform/internal/phiguard"

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "property"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// The events this module emits.
const (
	EventLeaseActivated   = "property.lease_activated"
	EventLeaseEnded       = "property.lease_ended"
	EventChargePosted     = "property.charge_posted"
	EventPaymentSucceeded = "property.payment_succeeded"
	EventRequestOpened    = "property.request_opened"
	EventRequestClosed    = "property.request_closed"
)

// ManifestField is one field of the module in the manifest.
type ManifestField struct {
	Name  string
	Class phiguard.Class
}

// ModuleManifest is what this module declares about itself.
type ModuleManifest struct {
	Name            string
	Version         string
	Owner           string
	Fields          []ManifestField
	Events          []string // emitted
	Listens         []string // listened to
	OutsideServices []string
}

// Manifest returns the manifest of the property module. Its fields come from
// the table RegisterFields registers. The caller gets fresh slices.
func Manifest() ModuleManifest {
	fs := allFields()
	m := ModuleManifest{
		Name: manifestName, Version: manifestVersion, Owner: manifestOwner,
		Fields: make([]ManifestField, len(fs)),
		Events: []string{EventLeaseActivated, EventLeaseEnded, EventChargePosted, EventPaymentSucceeded,
			EventRequestOpened, EventRequestClosed},
		Listens: []string{},
		OutsideServices: []string{"payment processor (shared with payments, not chosen)",
			"email or SMS sender through the notify gateway (not chosen)"},
	}
	for i, f := range fs {
		m.Fields[i] = ManifestField{Name: f.name, Class: f.class}
	}
	return m
}
