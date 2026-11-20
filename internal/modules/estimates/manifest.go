package estimates

import (
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/phiguard"
)

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "estimates"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// Events this module listens to, published by Scheduling.
const (
	listenAppointmentBooked  = "appointment.booked"
	listenAppointmentChanged = "appointment.changed"
)

// ManifestField is one field in the manifest: its registered name and class.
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
	Events          []string
	Listens         []string
	OutsideServices []string
}

// Manifest returns the module's manifest. Its fields come from the same
// table RegisterFields uses, so the two cannot drift apart. The caller gets
// fresh slices.
func Manifest() ModuleManifest {
	m := ModuleManifest{
		Name:            manifestName,
		Version:         manifestVersion,
		Owner:           manifestOwner,
		Fields:          make([]ManifestField, 0, len(fieldTable)),
		Events:          []string{estapi.EventGFEIssued, estapi.EventGFESuperseded, estapi.EventSuperbillIssued},
		Listens:         []string{listenAppointmentBooked, listenAppointmentChanged},
		OutsideServices: []string{},
	}
	for _, f := range fieldTable {
		m.Fields = append(m.Fields, ManifestField{Name: f.name, Class: f.class})
	}
	return m
}
