// Package allied is the assembly of the allied health suite (suites build,
// 2026-12-07): cash-pay chiropractic, physiotherapy, massage, occupational
// and speech therapy. It is the clinic build without insurance claims,
// with home exercise programs, on the Full core: the protective switches
// are locked at their full level. It imports only the wiring packages of
// the modules it lists; it carries no property or construction module.
package allied

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	clinicalwire "newmill-platform/internal/wire/clinical"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	estimateswire "newmill-platform/internal/wire/estimates"
	exerciseswire "newmill-platform/internal/wire/exercises"
	formswire "newmill-platform/internal/wire/forms"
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

// Modules is the allied build's modules, in Requires order.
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
		estimateswire.Module(),
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		exerciseswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the allied product.
func Profile() build.Profile { return build.Allied }

// Full is true: the allied build runs on the Full core.
func Full() bool { return true }

// Tags is the allied build's tags. The scanner's window is not in it.
func Tags() []string { return assembly.Tags("allied", Modules()) }
