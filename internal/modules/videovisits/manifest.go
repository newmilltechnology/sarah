package videovisits

import "newmill-platform/internal/phiguard"

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "videovisits"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// The events this module emits.
const (
	EventVisitOpened       = "videovisits.visit.opened"
	EventVisitGuestWaiting = "videovisits.visit.guest_waiting"
	EventVisitStarted      = "videovisits.visit.started"
	EventVisitEnded        = "videovisits.visit.ended"
	EventVisitExpired      = "videovisits.visit.expired"
	EventVisitCancelled    = "videovisits.visit.cancelled"
	EventVisitJoined       = "videovisits.visit.joined"
	EventVisitJoinRefused  = "videovisits.visit.join_refused"
)

// ManifestField is one field of the module and its sensitivity class.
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
	OutsideServices []string
}

// Manifest returns the module's manifest, built from the same tables as
// RegisterFields so the two cannot drift. Every slice is fresh.
func Manifest() ModuleManifest {
	m := ModuleManifest{
		Name:    manifestName,
		Version: manifestVersion,
		Owner:   manifestOwner,
		Fields:  make([]ManifestField, 0, len(visitFields)+len(tokenFields)),
		Events: []string{
			EventVisitOpened, EventVisitGuestWaiting, EventVisitStarted,
			EventVisitEnded, EventVisitExpired, EventVisitCancelled,
			EventVisitJoined, EventVisitJoinRefused,
		},
		// Peer to peer (D2): video goes between the two ends; a relay we host
		// forwards packets it cannot read when a direct path fails.
		OutsideServices: []string{"self-hosted TURN relay (no vendor)"},
	}
	for _, f := range visitFields {
		m.Fields = append(m.Fields, ManifestField{Name: visitPrefix + f.name, Class: f.class})
	}
	for _, f := range tokenFields {
		m.Fields = append(m.Fields, ManifestField{Name: tokenPrefix + f.name, Class: f.class})
	}
	return m
}
