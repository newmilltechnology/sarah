//go:build !assembly || a_law

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/conflicts"
	"newmill-platform/internal/modules/deadlines"
)

// Law makes one synthetic law firm over pool (the law build's migrations
// already applied): its admin and one staff member, eight clients, four
// matters whose deadlines fill the deadline board (an overdue answer, a
// court date, an extension), and the conflict register: the firm's
// parties, an open check that finds one of them under another name, a
// cleared check and a waived conflict. It is not HIPAA-covered. It
// returns the firm's id and the text of its logins, which holds passwords
// and TOTP secrets: write it only to a file the caller creates, never to a
// log.
func Law(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Law Firm",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Staff"}}, deadlines.Spec(), conflicts.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	const suit = "SYNTH v. SYNTH Holdings"
	seedMatters(w, now, b.clients, "SYNTH Admin", []matter{
		{client: 0, name: suit, typ: "Litigation", fee: "Contingency", opened: -60, deadlines: []deadline{
			{what: "SYNTH answer to the claim", typ: "Response due", due: -2, statuses: []string{"in_progress"}},
			{what: "SYNTH case management conference", typ: "Court date", due: 14},
			{what: "SYNTH counterclaim limitation date", typ: "Limitation date", due: 90},
		}},
		{client: 1, name: "SYNTH purchase of 12 SYNTH Lane", typ: "Real estate", fee: "Fixed fee", opened: -30, deadlines: []deadline{
			{what: "SYNTH title review", typ: "Internal review", due: 7, statuses: []string{"in_review"}},
			{what: "SYNTH closing", typ: "Meeting", due: 21, statuses: []string{"in_progress"}},
		}},
		{client: 2, name: "SYNTH estate plan", typ: "Wills and estates", fee: "Fixed fee", opened: -20, deadlines: []deadline{
			{what: "SYNTH draft the wills", typ: "Other", due: -5, statuses: []string{"done"}},
			{what: "SYNTH signing meeting", typ: "Meeting", due: 10},
		}},
		{client: 3, name: "SYNTH employment dispute", typ: "Employment", fee: "Hourly", opened: -15, deadlines: []deadline{
			{what: "SYNTH reply to the demand letter", typ: "Response due", due: 18, original: 4, statuses: []string{"extended"}},
		}},
	})

	// The conflict register: the firm's own clients and the other side.
	m := conflicts.ModuleName
	for _, p := range []fields{
		{"name": b.names[0], "role": "Client", "client": b.clients[0], "matter": suit, "since": day(now, -60)},
		{"name": "SYNTH Holdings Ltd", "aliases": "SYNTH Holdings Group\nSYNTH Hold Co", "role": "Opposing party", "matter": suit, "since": day(now, -60)},
		{"name": "SYNTH Opposing Counsel LLP", "role": "Opposing counsel", "matter": suit, "since": day(now, -60)},
		{"name": b.names[1], "role": "Client", "client": b.clients[1], "matter": "SYNTH purchase of 12 SYNTH Lane", "since": day(now, -30)},
		{"name": "SYNTH Former Client Co", "role": "Former client", "since": day(now, -900)},
	} {
		w.add(m, "party", "", p)
	}
	// Open today: a new matter against a company the firm already faces under another name.
	w.add(m, "check", "", fields{"on": day(now, 0), "matter": "SYNTH lease dispute for SYNTH Bakery",
		"names": "SYNTH Bakery\nSYNTH Holdings Group\nSYNTH Landlord Services", "by": "SYNTH Staff"})
	cleared := w.add(m, "check", "", fields{"on": day(now, -20), "matter": "SYNTH estate plan", "names": b.names[2],
		"by": "SYNTH Staff", "decision": "SYNTH: no party matched."})
	w.move(m, cleared, "cleared")
	waived := w.add(m, "check", "", fields{"on": day(now, -15), "matter": "SYNTH employment dispute",
		"names": b.names[3] + "\nSYNTH Former Client Co", "by": "SYNTH Admin",
		"decision": "SYNTH: the other side is a former client of the firm, on an unrelated matter.",
		"waiver":   "SYNTH: both consented in writing; the letters are on file."})
	w.move(m, waived, "conflict", "waived")
	return b.done(ctx, pool, w, "law firm")
}
