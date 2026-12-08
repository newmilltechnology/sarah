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
	conflictswire "newmill-platform/internal/wire/conflicts"
	constructionwire "newmill-platform/internal/wire/construction"
	credentialswire "newmill-platform/internal/wire/credentials"
	customerswire "newmill-platform/internal/wire/customers"
	deadlineswire "newmill-platform/internal/wire/deadlines"
	documentswire "newmill-platform/internal/wire/documents"
	druglogwire "newmill-platform/internal/wire/druglog"
	equipmentwire "newmill-platform/internal/wire/equipment"
	estimateswire "newmill-platform/internal/wire/estimates"
	exerciseswire "newmill-platform/internal/wire/exercises"
	formswire "newmill-platform/internal/wire/forms"
	injectableswire "newmill-platform/internal/wire/injectables"
	inspectionswire "newmill-platform/internal/wire/inspections"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	kennelswire "newmill-platform/internal/wire/kennels"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	partswire "newmill-platform/internal/wire/parts"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	progressnoteswire "newmill-platform/internal/wire/progressnotes"
	propertywire "newmill-platform/internal/wire/property"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	suitewordswire "newmill-platform/internal/wire/suitewords"
	swimwire "newmill-platform/internal/wire/swim"
	taskswire "newmill-platform/internal/wire/tasks"
	vehicleswire "newmill-platform/internal/wire/vehicles"
	videovisitswire "newmill-platform/internal/wire/videovisits"
	volunteerswire "newmill-platform/internal/wire/volunteers"
	workoutswire "newmill-platform/internal/wire/workouts"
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
		// The suites (2026-12-07): their words, then their record modules.
		suitewordswire.Module(),
		vehicleswire.Module(),
		inspectionswire.Module(),
		partswire.Module(),
		exerciseswire.Module(),
		deadlineswire.Module(),
		conflictswire.Module(),
		injectableswire.Module(),
		equipmentwire.Module(),
		kennelswire.Module(),
		workoutswire.Module(),
		credentialswire.Module(),
		druglogwire.Module(),
		volunteerswire.Module(),
		swimwire.Module(),
		classeswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}
