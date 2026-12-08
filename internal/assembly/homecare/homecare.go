// Package homecare is the assembly of the non-medical home care suite
// (suites build, 2026-12-07): the clinical layer (clients, the caregivers
// on each client's care team, visit notes), mileage, and the staff
// credential register, on the Full core. It imports only the wiring
// packages of the modules it lists. EVV and care plans are not in it yet.
package homecare

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	clinicalwire "newmill-platform/internal/wire/clinical"
	credentialswire "newmill-platform/internal/wire/credentials"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	progressnoteswire "newmill-platform/internal/wire/progressnotes"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the homecare build's modules, in Requires order.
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
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		mileagewire.Module(),
		credentialswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the homecare product.
func Profile() build.Profile { return build.HomeCare }

// Full is true: the homecare build runs on the Full core.
func Full() bool { return true }

// Tags is the homecare build's tags. The scanner's window is not in it.
func Tags() []string { return assembly.Tags("homecare", Modules()) }
