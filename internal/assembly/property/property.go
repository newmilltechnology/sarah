// Package property is the assembly of the property build: the neutral
// base modules and the property layer (plan v2), on the Lite core: the
// protective switches stay adjustable. It imports only the wiring
// packages of the modules it lists; it carries no clinical module.
package property

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	propertywire "newmill-platform/internal/wire/property"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the property build's modules, in Requires order. Scheduling
// and reminders are here because the portal and property require them.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		reminderswire.Module(),
		portalwire.Module(),
		propertywire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the property product.
func Profile() build.Profile { return build.Property }

// Full is false: the property build runs on the Lite core.
func Full() bool { return false }

// Tags is the property build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("property", Modules(), "scanning") }
