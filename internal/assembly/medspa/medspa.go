// Package medspa is the assembly of the med spa suite (suites build,
// 2026-12-07): the clinical layer (intake, consents, treatment notes),
// with the injectable product log (lots, expiry, every use by client), on
// the Full core, since much of its work is health information. It imports
// only the wiring packages of the modules it lists.
package medspa

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	clinicalwire "newmill-platform/internal/wire/clinical"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	injectableswire "newmill-platform/internal/wire/injectables"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	progressnoteswire "newmill-platform/internal/wire/progressnotes"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	taskswire "newmill-platform/internal/wire/tasks"
	videovisitswire "newmill-platform/internal/wire/videovisits"
)

// Modules is the medspa build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		aiwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		clinicalwire.Module(),
		progressnoteswire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		reminderswire.Module(),
		videovisitswire.Module(),
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		injectableswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the medspa product.
func Profile() build.Profile { return build.MedSpa }

// Full is true: the medspa build runs on the Full core.
func Full() bool { return true }

// Tags is the medspa build's tags. The scanner's window is not in it.
func Tags() []string { return assembly.Tags("medspa", Modules()) }
