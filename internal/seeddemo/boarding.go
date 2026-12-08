//go:build !assembly || a_petcare || a_vet

package seeddemo

import (
	"time"

	"newmill-platform/internal/modules/kennels"
)

// seedBoarding fills the boarding board for the first five of owners: five
// runs and suites, a dog in today with its care log, a day guest, a cat and
// a dog arriving in the next days, and a dog that went home last week.
// staff names who logged the care.
func seedBoarding(w *recs, now time.Time, owners []string, staff string) {
	m := kennels.ModuleName
	runs := map[string]string{}
	for _, r := range []fields{
		{"name": "SYNTH Run 1", "type": "Kennel run", "size": "Large"},
		{"name": "SYNTH Run 2", "type": "Kennel run", "size": "Medium"},
		{"name": "SYNTH Suite A", "type": "Suite", "size": "Any"},
		{"name": "SYNTH Cat Condo 1", "type": "Cat condo", "size": "Small"},
		{"name": "SYNTH Daycare", "type": "Daycare group", "size": "Any"},
	} {
		runs[r["name"]] = w.add(m, "run", "", r).ID
	}
	in := w.add(m, "stay", runs["SYNTH Run 1"], fields{"owner": owners[0], "pet": "SYNTH Biscuit", "species": "Dog", "breed": "SYNTH mixed",
		"arrive": day(now, -2), "leave": day(now, 2), "vaccines": "yes", "feeding": "SYNTH: one cup morning and evening.",
		"medication": "SYNTH: one tablet at noon, with food.", "contact": "SYNTH: the owner's mobile."})
	in = w.move(m, in, "checked_in")
	for _, c := range []fields{
		{"on": day(now, 0), "time": "08:00", "what": kennels.Fed, "by": staff},
		{"on": day(now, 0), "time": "09:30", "what": kennels.Walk, "note": "SYNTH: twenty minutes on the trail.", "by": staff},
		{"on": day(now, 0), "time": "12:00", "what": kennels.Medication, "note": "SYNTH: one tablet with food, as the owner wrote.", "by": staff},
	} {
		w.add(m, "care", in.ID, c)
	}
	guest := w.add(m, "stay", runs["SYNTH Daycare"], fields{"owner": owners[4], "pet": "SYNTH Juniper", "species": "Dog",
		"arrive": day(now, 0), "leave": day(now, 0), "vaccines": "yes"})
	guest = w.move(m, guest, "checked_in")
	w.add(m, "care", guest.ID, fields{"on": day(now, 0), "time": "10:00", "what": "Play", "by": staff})
	w.add(m, "stay", runs["SYNTH Run 2"], fields{"owner": owners[1], "pet": "SYNTH Pepper", "species": "Dog",
		"arrive": day(now, 1), "leave": day(now, 4), "vaccines": "yes"})
	w.add(m, "stay", runs["SYNTH Cat Condo 1"], fields{"owner": owners[2], "pet": "SYNTH Mittens", "species": "Cat",
		"arrive": day(now, 3), "leave": day(now, 10), "notes": "SYNTH: vaccination record still to come."})
	gone := w.add(m, "stay", runs["SYNTH Suite A"], fields{"owner": owners[3], "pet": "SYNTH Rocket", "species": "Dog",
		"arrive": day(now, -9), "leave": day(now, -6), "vaccines": "yes"})
	gone = w.move(m, gone, "checked_in")
	w.add(m, "care", gone.ID, fields{"on": day(now, -8), "time": "18:00", "what": kennels.Fed, "by": staff})
	w.move(m, gone, "checked_out")
}
