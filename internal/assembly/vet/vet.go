// Package vet is the assembly of the veterinary suite (suites build,
// 2026-12-07): the clinical layer (owners as clients, the veterinary team
// on each client's care team, notes), the controlled drug log and the
// boarding board, on the Lite core: animal records are not health
// information under HIPAA. It imports only the wiring packages of the
// modules it lists.
package vet

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	aiwire "newmill-platform/internal/wire/ai"
	clinicalwire "newmill-platform/internal/wire/clinical"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	druglogwire "newmill-platform/internal/wire/druglog"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	kennelswire "newmill-platform/internal/wire/kennels"
	messagingwire "newmill-platform/internal/wire/messaging"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	progressnoteswire "newmill-platform/internal/wire/progressnotes"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	suitewordswire "newmill-platform/internal/wire/suitewords"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the vet build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		aiwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		// The kennel attendant's customer grant; the clinical layer keeps
		// its own words, so suitewords sets none here.
		suitewordswire.Module(),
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
		kennelswire.Module(),
		druglogwire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the vet product.
func Profile() build.Profile { return build.Vet }

// Full is false: the vet build runs on the Lite core.
func Full() bool { return false }

// Tags is the vet build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("vet", Modules(), "scanning") }
