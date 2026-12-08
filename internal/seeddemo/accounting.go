//go:build !assembly || a_accounting

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/deadlines"
)

// Accounting makes one synthetic accounting firm over pool (the
// accounting build's migrations already applied): its admin and one staff
// member, eight clients, and five matters (tax returns, bookkeeping,
// payroll, advisory) whose deadlines fill the deadline board: one overdue,
// several in the next 30 days, one extended, done and later ones. It is
// not HIPAA-covered. It returns the firm's id and the text of its logins,
// which holds passwords and TOTP secrets: write it only to a file the
// caller creates, never to a log.
func Accounting(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Accounting Firm",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Staff"}}, deadlines.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	seedMatters(w, now, b.clients, "SYNTH Staff", []matter{
		{client: 0, name: "SYNTH personal tax return", typ: "Tax return", fee: "Fixed fee", opened: -40, deadlines: []deadline{
			{what: "SYNTH client documents in", typ: "Client documents due", due: -3, statuses: []string{"waiting_on_client"}},
			{what: "SYNTH file the return", typ: "Filing", due: 12, statuses: []string{"in_progress"}},
		}},
		{client: 1, name: "SYNTH quarterly bookkeeping", typ: "Bookkeeping", fee: "Retainer", opened: -200, deadlines: []deadline{
			{what: "SYNTH reconcile the quarter", typ: "Internal review", due: 5, statuses: []string{"in_review"}},
			{what: "SYNTH sales tax filing", typ: "Filing", due: 20},
		}},
		{client: 2, name: "SYNTH payroll", typ: "Payroll", fee: "Retainer", opened: -300, deadlines: []deadline{
			{what: "SYNTH payroll tax deposit", typ: "Payment", due: 8},
			{what: "SYNTH year-end payroll forms", typ: "Filing", due: 45},
		}},
		{client: 3, name: "SYNTH business tax return", typ: "Tax return", fee: "Hourly", opened: -120, deadlines: []deadline{
			{what: "SYNTH engagement letter signed", typ: "Other", due: -100, statuses: []string{"done"}},
			{what: "SYNTH file the extended return", typ: "Filing", due: 25, original: -10, statuses: []string{"extended"}},
		}},
		{client: 4, name: "SYNTH advisory: new company", typ: "Advisory", fee: "Hourly", opened: -90, closed: true, deadlines: []deadline{
			{what: "SYNTH planning meeting", typ: "Meeting", due: -60, statuses: []string{"done"}},
		}},
	})
	return b.done(ctx, pool, w, "accounting firm")
}
