package claims

import "newmill-platform/internal/phiguard"

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "claims"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// The events this module emits. They are audit actions as well: each carries
// ids only, never a field value.
const (
	EventClaimCreated        = "claims.claim.created"
	EventClaimUpdated        = "claims.claim.updated"
	EventClaimStatusChanged  = "claims.claim.status_changed"
	EventClaimSubmitted      = "claims.claim.submitted"
	EventRemittancePosted    = "claims.remittance.posted"
	EventCoverageSaved       = "claims.coverage.saved"
	EventPayerSaved          = "claims.payer.saved"
	EventSettingsChanged     = "claims.settings.changed"
	EventSettingsRefused     = "claims.settings.refused"
	EventAcknowledgementRead = "claims.acknowledgement.applied"
)

var events = []string{
	EventClaimCreated,
	EventClaimUpdated,
	EventClaimStatusChanged,
	EventClaimSubmitted,
	EventRemittancePosted,
	EventCoverageSaved,
	EventPayerSaved,
	EventSettingsChanged,
	EventSettingsRefused,
	EventAcknowledgementRead,
}

// ManifestField is one field of the module: its registered phiguard name and
// its sensitivity class.
type ManifestField struct {
	Name  string
	Class phiguard.Class
}

// ModuleManifest is what this module declares about itself.
type ModuleManifest struct {
	Name    string
	Version string
	Owner   string
	Fields  []ManifestField
	Events  []string
	// OutsideServices lists services outside this repository the module
	// needs. It is empty: the only clearinghouse is the local fake, and
	// choosing a real one is the operator's decision.
	OutsideServices []string
}

// Manifest returns the manifest of the Claims module. Fields come from the
// same table RegisterFields registers, so the two cannot drift apart. The
// caller gets fresh slices.
func Manifest() ModuleManifest {
	m := ModuleManifest{
		Name:            manifestName,
		Version:         manifestVersion,
		Owner:           manifestOwner,
		Events:          append([]string(nil), events...),
		OutsideServices: []string{},
	}
	for _, t := range specs {
		for _, f := range t.fields {
			m.Fields = append(m.Fields, ManifestField{Name: prefix + t.segment + f.name, Class: f.class})
		}
	}
	return m
}
