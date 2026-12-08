// Package all is the assembly that carries every module, in the order
// plan v2 gives them (2026-11-22). It imports only the wiring packages
// of the modules it lists; the neutral assembly (internal/assembly/
// neutral) imports none.
package all

import (
	"newmill-platform/internal/module"
	aewire "newmill-platform/internal/wire/ai"
	claimswire "newmill-platform/internal/wire/claims"
	classeswire "newmill-platform/internal/wire/classes"
	clinicalwire "newmill-platform/internal/wire/clinical"
	constructionwire "newmill-platform/internal/wire/construction"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	estimateswire "newmill-platform/internal/wire/estimates"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	progressnoteswire "newmill-platform/internal/wire/progressnotes"
	propertywire "newmill-platform/internal/wire/property"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	swimwire "newmill-platform/internal/wire/swim"
	taskswire "newmill-platform/internal/wire/tasks"
	videovisitswire "newmill-platform/internal/wire/videovisits"
)

// Modules is every module: the build as it has been until now, in
// Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		aewire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		clinicalwire.Module(),
		progressnoteswire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		reminderswire.Module(),
		claimswire.Module(),
		videovisitswire.Module(),
		estimateswire.Module(),
		portalwire.Module(),
		propertywire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		mileagewire.Module(),
		constructionwire.Module(),
		swimwire.Module(),
		classeswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}
