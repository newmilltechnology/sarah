// Package allmigrations merges the core migrations with every module's, in
// the version order internal/migrate keeps: core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, Progress Notes 3001-3999, Payments 4001-4999, Estimates 5001-5999, Notify 6001-6999, Video Visits 7001-7999, Portal 8001-8999, Claims 9001-9999, Property 10001-10999, Documents 11001-11999, Staff Time 12001-12999, Tasks 13001-13999, Messaging 14001-14999, Forms 15001-15999, Invoicing 16001-16999, Clinical 18001-18999, the suites' record modules 41001-53999, Swim 62001-62999. A database that serves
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
	conflictsmigrations "newmill-platform/internal/modules/conflicts/migrations"
	conmigrations "newmill-platform/internal/modules/construction/migrations"
	credentialsmigrations "newmill-platform/internal/modules/credentials/migrations"
	clientmigrations "newmill-platform/internal/modules/customers/migrations"
	deadlinesmigrations "newmill-platform/internal/modules/deadlines/migrations"
	docmigrations "newmill-platform/internal/modules/documents/migrations"
	druglogmigrations "newmill-platform/internal/modules/druglog/migrations"
	equipmentmigrations "newmill-platform/internal/modules/equipment/migrations"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	exercisesmigrations "newmill-platform/internal/modules/exercises/migrations"
	formsmigrations "newmill-platform/internal/modules/forms/migrations"
	injectablesmigrations "newmill-platform/internal/modules/injectables/migrations"
	inspectionsmigrations "newmill-platform/internal/modules/inspections/migrations"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	kennelsmigrations "newmill-platform/internal/modules/kennels/migrations"
	msgmigrations "newmill-platform/internal/modules/messaging/migrations"
	milmigrations "newmill-platform/internal/modules/mileage/migrations"
	partsmigrations "newmill-platform/internal/modules/parts/migrations"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	portalmigrations "newmill-platform/internal/modules/portal/migrations"
	notesmigrations "newmill-platform/internal/modules/progressnotes/migrations"
	propmigrations "newmill-platform/internal/modules/property/migrations"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	stmigrations "newmill-platform/internal/modules/stafftime/migrations"
	swimmigrations "newmill-platform/internal/modules/swim/migrations"
	taskmigrations "newmill-platform/internal/modules/tasks/migrations"
	vehiclesmigrations "newmill-platform/internal/modules/vehicles/migrations"
	telemigrations "newmill-platform/internal/modules/videovisits/migrations"
	volunteersmigrations "newmill-platform/internal/modules/volunteers/migrations"
	workoutsmigrations "newmill-platform/internal/modules/workouts/migrations"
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
		// The suites' record modules, 41001 to 53999 (suites build, 2026-12-07).
		vehiclesmigrations.FS,
		inspectionsmigrations.FS,
		partsmigrations.FS,
		exercisesmigrations.FS,
		deadlinesmigrations.FS,
		conflictsmigrations.FS,
		injectablesmigrations.FS,
		equipmentmigrations.FS,
		kennelsmigrations.FS,
		workoutsmigrations.FS,
		credentialsmigrations.FS,
		druglogmigrations.FS,
		volunteersmigrations.FS,
		// Swim, 62001 to 62999 (Nicky, 2026-12-08).
		swimmigrations.FS,
		clsmigrations.FS,
	)
}
