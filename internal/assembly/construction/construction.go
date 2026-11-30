// Package construction is the assembly of the construction build: the
// neutral base modules, mileage, and the construction layer (sites, site
// logs, safety checks and the crew board; construction design v1, approved
// by Nicky), on the Lite core: the protective switches stay adjustable. It
// imports only the wiring packages of the modules it lists; it carries no
// clinical or property module.
package construction

import (
	"newmill-platform/internal/assembly"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	constructionwire "newmill-platform/internal/wire/construction"
	customerswire "newmill-platform/internal/wire/customers"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	invoicingwire "newmill-platform/internal/wire/invoicing"
	messagingwire "newmill-platform/internal/wire/messaging"
	mileagewire "newmill-platform/internal/wire/mileage"
	notificationswire "newmill-platform/internal/wire/notifications"
	paymentswire "newmill-platform/internal/wire/payments"
	reportingwire "newmill-platform/internal/wire/reporting"
	schedulingwire "newmill-platform/internal/wire/scheduling"
	stafftimewire "newmill-platform/internal/wire/stafftime"
	taskswire "newmill-platform/internal/wire/tasks"
)

// Modules is the construction build's modules, in Requires order.
func Modules() []module.Module {
	return []module.Module{
		reportingwire.Module(),
		documentswire.Module(), // before customers, which registers its owner type
		customerswire.Module(),
		schedulingwire.Module(),
		paymentswire.Module(),
		notificationswire.Module(),
		stafftimewire.Module(),
		taskswire.Module(),
		messagingwire.Module(),
		invoicingwire.Module(),
		formswire.Module(),
		mileagewire.Module(),
		constructionwire.Module(),
		// A new module adds its own line here, in Requires order.
	}
}

// Profile is the construction product.
func Profile() build.Profile { return build.Construction }

// Full is false: the construction build runs on the Lite core.
func Full() bool { return false }

// Tags is the construction build's tags, the scanner's window with them.
func Tags() []string { return assembly.Tags("construction", Modules(), "scanning") }
