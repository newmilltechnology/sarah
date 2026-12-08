// Package fitness is the assembly of the fitness and yoga studio suite
// (suites build, 2026-12-07): the neutral base in a studio's words
// (members, sessions), with assessments, training plans and session logs,
// on the Lite core. It imports only the wiring packages of the modules it
// lists.
package fitness

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	classeswire "newmill-platform/internal/wire/classes"
	customerswire "newmill-platform/internal/wire/customers"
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
	workoutswire "newmill-platform/internal/wire/workouts"
)

// Modules is the fitness build's modules, in Requires order.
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
		workoutswire.Module(),
		classeswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the fitness product.
func Profile() build.Profile { return build.Fitness }

// Full is false: the fitness build runs on the Lite core.
func Full() bool { return false }

// Tags is the fitness build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("fitness", Modules(), "scanning") }
