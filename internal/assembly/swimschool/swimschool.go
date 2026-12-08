// Package swimschool is the assembly of the swim school build, for a
// business that teaches children to swim (Nicky, 2026-12-08). It is the neutral base modules a swim
// school uses (customers for families, scheduling, the portal for
// parents, payments and invoicing, forms for waivers and intake,
// messaging and reminders) plus the swim layer (levels, skills,
// progress), on the Lite core: a swim school is not HIPAA-covered. It
// imports only the wiring packages of the modules it lists; it carries no
// clinical, property or construction module.
//
// Classes, online booking rules and memberships join it when their
// modules reach main (the modules thread's branches); each adds its own
// line below.
package swimschool

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	classeswire "newmill-platform/internal/wire/classes"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	portalwire "newmill-platform/internal/wire/portal"
	reminderswire "newmill-platform/internal/wire/reminders"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	swimwire "newmill-platform/internal/wire/swim"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the swim school build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		reminderswire.Module(),
		portalwire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		swimwire.Module(),
		classeswire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the swim school product.
func Profile() build.Profile { return build.SwimSchool }

// Full is false: the swim school build runs on the Lite core.
func Full() bool { return false }

// Tags is the swim school build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("swimschool", Modules(), "scanning") }
