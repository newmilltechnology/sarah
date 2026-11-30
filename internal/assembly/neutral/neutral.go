// Package neutral is the assembly of the neutral build: the core and the
// neutral base modules (plan v2), with no industry layer, on the Lite
// core: the protective switches stay adjustable. It imports only the
// wiring packages of the modules it lists: a neutral server binary links
// no clinical or property code, and its database gets no clinical or
// property tables.
package neutral

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the neutral build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		aiwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		mileagewire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the neutral product.
func Profile() build.Profile { return build.Neutral }

// Full is false: the neutral build runs on the Lite core.
func Full() bool { return false }

// Tags is the neutral build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("neutral", Modules(), "scanning") }
