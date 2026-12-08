// Package autorepair is the assembly of the auto repair suite (suites
// build, 2026-12-07): the neutral base in a shop's words, with vehicles
// and their odometer history, digital inspections, and the parts
// inventory at the shop's own prices (no outside labour guide or
// catalogue), on the Lite core. It imports only the wiring packages of
// the modules it lists.
package autorepair

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	inspectionswire "newmill-platform/internal/wire/inspections"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	partswire "newmill-platform/internal/wire/parts"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	suitewordswire "newmill-platform/internal/wire/suitewords"
	taskswire "newmill-platform/internal/wire/tasks"
	vehicleswire "newmill-platform/internal/wire/vehicles"
)

// Modules is the autorepair build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		aiwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		suitewordswire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		reminderswire.Module(),
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		mileagewire.Module(),
		vehicleswire.Module(),
		inspectionswire.Module(),
		partswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the autorepair product.
func Profile() build.Profile { return build.AutoRepair }

// Full is false: the autorepair build runs on the Lite core.
func Full() bool { return false }

// Tags is the autorepair build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("autorepair", Modules(), "scanning") }
