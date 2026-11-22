package payments

import "newmill-platform/internal/phiguard"

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "payments"
	manifestVersion = "0.2.0"
	manifestOwner   = "New Mill Technology"
)

// The events this module emits.
const (
	EventChargeCreated    = "payment.charge_created"
	EventChargeVoided     = "payment.charge_voided"
	EventPaymentSucceeded = "payment.succeeded"
	EventPaymentFailed    = "payment.failed"
	EventPaymentRefunded  = "payment.refunded"
)

// The scheduling events this module listens to, in the scheduling module's
// own words.
const (
	ListenBookingAttended      = "appointment.attended"
	ListenBookingLateCancelled = "appointment.late_cancelled"
	ListenBookingNoShow        = "appointment.no_show"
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

// Manifest returns the manifest of the payments module. Its fields come from
// the same table RegisterFields registers, so the two cannot drift apart. The
// caller gets fresh slices.
func Manifest() ModuleManifest {
	fs := allFields()
	m := ModuleManifest{
		Name:    manifestName,
		Version: manifestVersion,
		Owner:   manifestOwner,
		Fields:  make([]ManifestField, len(fs)),
		Events: []string{
			EventChargeCreated, EventChargeVoided, EventPaymentSucceeded,
			EventPaymentFailed, EventPaymentRefunded,
		},
		Listens: []string{
			ListenBookingAttended, ListenBookingLateCancelled, ListenBookingNoShow,
		},
		OutsideServices: []string{"payment processor (not chosen)"},
	}
	for i, f := range fs {
		m.Fields[i] = ManifestField{Name: f.name, Class: f.class}
	}
	return m
}
