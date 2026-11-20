package portal

import "newmill-platform/internal/phiguard"

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "portal"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// ManifestField is one field of the module: its registered phiguard name and
// its class.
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
	// Events lists the audit actions this module records.
	Events []string
	// OutsideServices is empty: the portal needs nothing beyond the core.
	OutsideServices []string
}

// Manifest returns the portal module's manifest, from the same tables
// RegisterFields uses. The caller gets fresh slices.
func Manifest() ModuleManifest {
	m := ModuleManifest{Name: manifestName, Version: manifestVersion, Owner: manifestOwner, OutsideServices: []string{}}
	for _, name := range FieldNames() {
		m.Fields = append(m.Fields, ManifestField{Name: name, Class: classOf(name)})
	}
	m.Events = []string{
		AuditLinkMade, AuditLinkCheck, AuditLinkLocked, AuditLinkUsed, AuditLinkRevoked, AuditLinkList,
		AuditSubmissionStored, AuditSubmissionRead, AuditSubmissionList, AuditBookingRequested, AuditBookingDecided,
		AuditBookingList, AuditFormAdded,
	}
	return m
}
