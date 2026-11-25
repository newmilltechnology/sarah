package customers

import (
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/phiguard"
)

// The identity of this module, as the manifest reports it.
const (
	manifestName    = "customers"
	manifestVersion = "0.1.0"
	manifestOwner   = "New Mill Technology"
)

// The two event names this package adds to the three custapi already
// publishes for the customer lifecycle.
const (
	eventCustomerCreated = "customer.created"
	eventCustomerUpdated = "customer.updated"
)

// ManifestField is one field of the module in the manifest: its registered
// phiguard name and its sensitivity class.
type ManifestField struct {
	// Name is the field's full registered name, such as
	// "customers.emergency_contact.phone".
	Name string
	// Class is the field's sensitivity class as phiguard knows it.
	Class phiguard.Class
}

// ModuleManifest is what this module declares about itself: what it is called,
// who owns it, which fields it holds and at what class, which events it emits
// and which outside services it needs.
type ModuleManifest struct {
	Name    string
	Version string
	Owner   string
	// Fields lists every field of Customer with its class, in declaration order.
	Fields []ManifestField
	// Events lists the names of the events this module emits.
	Events []string
	// OutsideServices lists the services outside this repository the module
	// needs. It is empty: the Customers module needs none beyond the core.
	OutsideServices []string
}

// Manifest returns the manifest of the Customers module.
//
// The fields it reports come from the same table RegisterFields registers with
// phiguard and FieldNames lists, so the manifest and the registry cannot drift
// apart. The three lifecycle event names come from custapi for the same
// reason. The caller gets fresh slices in Fields, Events and OutsideServices and
// may modify them freely.
func Manifest() ModuleManifest {
	m := ModuleManifest{
		Name:            manifestName,
		Version:         manifestVersion,
		Owner:           manifestOwner,
		Fields:          make([]ManifestField, 0, len(customerFields)),
		Events:          make([]string, 0, 5),
		OutsideServices: []string{},
	}
	for _, f := range customerFields {
		m.Fields = append(m.Fields, ManifestField{Name: customerPrefix + f.name, Class: f.class})
	}
	m.Events = append(m.Events,
		eventCustomerCreated,
		eventCustomerUpdated,
		custapi.EventCustomerInactivated,
		custapi.EventCustomerArchived,
		custapi.EventCustomerReactivated,
	)
	return m
}
