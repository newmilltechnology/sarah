// Package suitewords is what each suite with no clinical layer calls its
// customers and scheduling's things (suites build, 2026-12-07): a law firm
// has clients and meetings, a gym has members and sessions, a shop has
// customers and jobs. A suite with the clinical layer (allied health, med
// spa, home care, veterinary) takes that layer's words, and the clinic,
// property, construction and neutral builds keep theirs, so For has none
// for them. It holds no database.
package suitewords

import (
	"newmill-platform/internal/build"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/scheduling/schedapi"
)

// ModuleName is the module's name.
const ModuleName = "suitewords"

// Words are one suite's words.
type Words struct {
	Customer custapi.Words
	Schedule schedapi.Words
}

func words(one, many, former, inactive, staff, staffMany, bookable, appointment string) Words {
	return Words{
		Customer: custapi.Words{One: one, Many: many, Former: former, InactiveLabel: inactive},
		Schedule: schedapi.Words{Staff: staff, StaffPlural: staffMany, Customer: upper(one), CustomerPlural: upper(many),
			BookableType: bookable, Appointment: appointment},
	}
}

func upper(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

var byBuild = map[build.Profile]Words{
	build.Accounting: words("client", "clients", "Former client", "Inactive", "Staff member", "Staff", "Meeting type", "Meeting"),
	build.Law:        words("client", "clients", "Former client", "Inactive", "Staff member", "Staff", "Meeting type", "Meeting"),
	build.Trades:     words("customer", "customers", "Former customer", "Inactive", "Technician", "Technicians", "Job type", "Job"),
	build.PetCare:    words("client", "clients", "Former client", "Inactive", "Staff member", "Staff", "Service", "Booking"),
	build.Fitness:    words("member", "members", "Former member", "Lapsed", "Trainer", "Trainers", "Session type", "Session"),
	build.AutoRepair: words("customer", "customers", "Former customer", "Inactive", "Technician", "Technicians", "Service", "Appointment"),
	build.Nonprofit:  words("contact", "contacts", "Former contact", "Inactive", "Staff member", "Staff", "Meeting type", "Meeting"),
}

// For is the words of suite p; false when p takes its words elsewhere.
func For(p build.Profile) (Words, bool) {
	w, ok := byBuild[p]
	return w, ok
}
