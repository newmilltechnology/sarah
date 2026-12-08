// Package law is the assembly of the law firm suite (suites build,
// 2026-12-07): the neutral base in a firm's words (clients, meetings),
// with matters and their deadlines and the conflict check, on the Lite
// core. No trust accounting. It imports only the wiring packages of the
// modules it lists.
package law

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	conflictswire "newmill-platform/internal/wire/conflicts"
	customerswire "newmill-platform/internal/wire/customers"
	deadlineswire "newmill-platform/internal/wire/deadlines"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	suitewordswire "newmill-platform/internal/wire/suitewords"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the law build's modules, in Requires order.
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
		deadlineswire.Module(),
		conflictswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the law product.
func Profile() build.Profile { return build.Law }

// Full is false: the law build runs on the Lite core.
func Full() bool { return false }

// Tags is the law build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("law", Modules(), "scanning") }
