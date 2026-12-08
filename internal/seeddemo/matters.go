//go:build !assembly || a_accounting || a_law

package seeddemo

import (
	"strconv"
	"time"

	"newmill-platform/internal/modules/deadlines"
)

// matter is one matter a firm's seed opens, for the client of that index.
type matter struct {
	client         int
	name, typ, fee string
	opened         int // days from today
	closed         bool
	deadlines      []deadline
}

// deadline is one of a matter's deadlines; due and original are days from
// today (original 0: none), and statuses are the moves after it is made.
type deadline struct {
	what, typ string
	due       int
	original  int
	statuses  []string
}

// seedMatters opens each matter with its deadlines, numbered SYNTH-<n>,
// with lead as the responsible person.
func seedMatters(w *recs, now time.Time, clients []string, lead string, ms []matter) {
	for i, m := range ms {
		mr := w.add(deadlines.ModuleName, "matter", "", fields{"client": clients[m.client], "name": m.name, "type": m.typ,
			"number": "SYNTH-" + strconv.Itoa(now.Year()) + "-" + strconv.Itoa(101+i), "lead": lead,
			"opened": day(now, m.opened), "fee": m.fee})
		for _, d := range m.deadlines {
			f := fields{"what": d.what, "due": day(now, d.due), "type": d.typ, "who": lead, "remind": "7"}
			if d.original != 0 {
				f["original"] = day(now, d.original)
			}
			dr := w.add(deadlines.ModuleName, "deadline", mr.ID, f)
			if len(d.statuses) > 0 {
				w.move(deadlines.ModuleName, dr, d.statuses...)
			}
		}
		if m.closed {
			w.move(deadlines.ModuleName, mr, "closed")
		}
	}
}
