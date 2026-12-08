// Package allmigrations merges the core migrations with every module's, in
// the version order internal/migrate keeps: core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, Progress Notes 3001-3999, Payments 4001-4999, Estimates 5001-5999, Notify 6001-6999, Video Visits 7001-7999, Portal 8001-8999, Claims 9001-9999, Property 10001-10999, Documents 11001-11999, Staff Time 12001-12999, Tasks 13001-13999, Messaging 14001-14999, Forms 15001-15999, Invoicing 16001-16999, Clinical 18001-18999, Swim 62001-62999. A database that serves
// the window applies
// this set; tests of one module may still apply only their own.
package allmigrations

import (
	"io/fs"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/ai/aimigrations"
	claimmigrations "newmill-platform/internal/modules/claims/migrations"
	clsmigrations "newmill-platform/internal/modules/classes/migrations"
	clinicalmigrations "newmill-platform/internal/modules/clinical/migrations"
	conmigrations "newmill-platform/internal/modules/construction/migrations"
	clientmigrations "newmill-platform/internal/modules/customers/migrations"
	docmigrations "newmill-platform/internal/modules/documents/migrations"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	formsmigrations "newmill-platform/internal/modules/forms/migrations"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	msgmigrations "newmill-platform/internal/modules/messaging/migrations"
	milmigrations "newmill-platform/internal/modules/mileage/migrations"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	portalmigrations "newmill-platform/internal/modules/portal/migrations"
	notesmigrations "newmill-platform/internal/modules/progressnotes/migrations"
	propmigrations "newmill-platform/internal/modules/property/migrations"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	stmigrations "newmill-platform/internal/modules/stafftime/migrations"
	swimmigrations "newmill-platform/internal/modules/swim/migrations"
	taskmigrations "newmill-platform/internal/modules/tasks/migrations"
	telemigrations "newmill-platform/internal/modules/videovisits/migrations"
	notifymigrations "newmill-platform/internal/notify/migrations"
	coremigrations "newmill-platform/server/migrations"
)

// FS returns the merged set.
func FS() (fs.FS, error) {
	return migrate.Merge(
		coremigrations.FS,
		clientmigrations.FS,
		schedmigrations.FS,
		notesmigrations.FS,
		paymigrations.FS,
		notifymigrations.FS,
		claimmigrations.FS,
		telemigrations.FS,
		estmigrations.FS,
		propmigrations.FS,
		stmigrations.FS,
		taskmigrations.FS,
		msgmigrations.FS,
		invmigrations.FS,
		formsmigrations.FS,
		// A new module adds its own line here.
		portalmigrations.FS,
		clinicalmigrations.FS,
		docmigrations.FS,
		aimigrations.FS,
		conmigrations.FS,
		milmigrations.FS,
		swimmigrations.FS,
		clsmigrations.FS,
	)
}
