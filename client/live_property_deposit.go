//go:build !assembly || m_property

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"newmill-platform/client/coreclient"
)

// The move-out deposit statement page: the desk itemizes deductions, the
// administrator settles once the lease has ended and records the refund
// when it is sent. The page is laid out to print as the statement.

// propertyDepositAPI is what the statement page asks of the server.
type propertyDepositAPI interface {
	PropertyDeposit(ctx context.Context, leaseID string) (coreclient.DepositStatement, error)
	AddDepositItem(ctx context.Context, leaseID, description string, cents int64) error
	VoidDepositItem(ctx context.Context, itemID string) error
	SettleDeposit(ctx context.Context, leaseID, on string) error
	RecordDepositRefund(ctx context.Context, leaseID, on string) error
}

var _ propertyDepositAPI = (*coreclient.Client)(nil)

var depositMessages = map[string]string{
	"item":    "Deduction added.",
	"ivoided": "Deduction taken off.",
	"settled": "Deposit settled. The statement is final; print it for the residents.",
	"refund":  "Refund recorded as sent.",
}

type depositItemRow struct {
	coreclient.DepositItem
	Amount string
}

type depositView struct {
	CanEdit    bool
	Admin      bool
	Today      string
	Lease      leaseRow
	Street     string
	Items      []depositItemRow
	Held       string
	Deductions string
	Balance    int64
	BalanceAbs string
	Result     int64
	ResultAbs  string
	SettledOn  string
}

// depositRoutes serves /property/leases/{id}/deposit and its posts;
// seg is the path split on "/", starting "property", "leases", id,
// "deposit".
func (h *liveHandler) depositRoutes(w http.ResponseWriter, r *http.Request, p propertyAPI, seg []string) {
	post := r.Method == http.MethodPost
	id := seg[2]
	back := "/property/leases/" + url.PathEscape(id) + "/deposit"
	switch {
	case len(seg) == 4 && !post:
		q := r.URL.Query()
		msg := depositMessages[q.Get("notice")]
		if msg == "" {
			msg = peopleMessages[q.Get("notice")]
		}
		h.depositPage(w, r, p, id, msg, propertyMessages[q.Get("error")])
		return
	case !post:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	today := h.clock().In(h.loc).Format("2006-01-02")
	switch {
	case len(seg) == 5 && seg[4] == "items":
		cents, ok := parseCents(r.FormValue("amount"))
		text := strings.TrimSpace(r.FormValue("description"))
		if !ok || text == "" {
			redirect(w, back+"?error=invalid")
			return
		}
		h.propertyBack(w, r, back, p.AddDepositItem(ctx, id, text, cents), "item")
	case len(seg) == 7 && seg[4] == "items" && seg[6] == "void":
		h.propertyBack(w, r, back, p.VoidDepositItem(ctx, seg[5]), "ivoided")
	case len(seg) == 5 && seg[4] == "settle":
		h.propertyBack(w, r, back, p.SettleDeposit(ctx, id, today), "settled")
	case len(seg) == 5 && seg[4] == "refund":
		h.propertyBack(w, r, back, p.RecordDepositRefund(ctx, id, today), "refund")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func (h *liveHandler) depositPage(w http.ResponseWriter, r *http.Request, p propertyAPI, id, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	d, err := p.PropertyDeposit(ctx, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := depositView{CanEdit: canEnroll(me.Role), Admin: me.Role == "admin", Today: h.clock().In(h.loc).Format("2006-01-02"),
		Lease: h.leaseRows(ctx, p, []coreclient.PropertyLease{d.Lease})[0], Held: dollars(d.HeldCents), Deductions: dollars(d.DeductionsCents),
		Balance: d.BalanceCents, BalanceAbs: dollars(abs(d.BalanceCents)), Result: d.ResultCents, ResultAbs: dollars(abs(d.ResultCents)), SettledOn: d.SettledOn}
	for _, it := range d.Items {
		v.Items = append(v.Items, depositItemRow{DepositItem: it, Amount: dollars(it.AmountCents)})
	}
	h.render(w, r, "property_deposit", pageView{Title: "Deposit statement", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v})
}

func abs(c int64) int64 {
	if c < 0 {
		return -c
	}
	return c
}

func init() {
	livePages["property_deposit"] = `{{define "content"}}{{$d := .Data}}{{$l := $d.Lease}}<div class="crumbs"><a href="/property/leases">Leases</a> · <a href="/property/leases/{{$l.ID}}">This lease</a></div>
<h1>Security deposit statement</h1>
<section class="panel">
  <p>{{$l.Unit}}<br>{{$l.Residents}}<br>Lease {{$l.Start}} to {{if $l.EndedOn}}{{$l.EndedOn}}{{else if $l.End}}{{$l.End}}{{else}}month to month{{end}}</p>
  {{if $d.SettledOn}}<p>Settled {{$d.SettledOn}}</p>{{else}}<p class="hint">Draft: the amounts below are what settling today would give.</p>{{end}}
  <table><tbody>
  <tr><td>Deposit held</td><td>{{$d.Held}}</td></tr>
  {{range $d.Items}}{{if not .Voided}}<tr><td>Less: {{.Description}}</td><td>-{{.Amount}}</td></tr>{{end}}{{end}}
  {{if not $d.SettledOn}}{{if gt $d.Balance 0}}<tr><td>Less: unpaid rent and charges</td><td>-{{$d.BalanceAbs}}</td></tr>{{else if lt $d.Balance 0}}<tr><td>Plus: credit on the account</td><td>{{$d.BalanceAbs}}</td></tr>{{end}}{{end}}
  <tr><th>{{if gt $d.Result 0}}Refund due to you{{else if lt $d.Result 0}}Still owed by you{{else}}Nothing due either way{{end}}</th><th>{{$d.ResultAbs}}</th></tr>
  </tbody></table>
</section>
{{if and $d.CanEdit (not $d.SettledOn)}}<section class="panel">
  <h2>Deductions</h2>
  {{if $d.Items}}<table><thead><tr><th>What</th><th>Amount</th><th></th></tr></thead><tbody>
  {{range $d.Items}}<tr><td>{{if .Voided}}<s>{{.Description}}</s>{{else}}{{.Description}}{{end}}</td><td>{{.Amount}}</td>
    <td>{{if not .Voided}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/deposit/items/{{.ID}}/void"><button type="submit" class="quiet">Take off</button></form>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No deductions.</p>{{end}}
  <form class="record" method="post" action="/property/leases/{{$l.ID}}/deposit/items">
    <label class="span2">What it is for <input name="description" required maxlength="200" placeholder="Carpet cleaning, bedroom"></label>
    <label>Amount <input name="amount" inputmode="decimal" required placeholder="125.00"></label>
    <div class="span2"><button type="submit">Add deduction</button></div>
  </form>
  <p class="hint">Describe the work, not a person: this text stays with the unit's history after a former resident's details are erased.</p>
</section>{{end}}
{{if $d.Admin}}{{if and (not $d.SettledOn) (eq $l.Status "ended")}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/deposit/settle"><button type="submit">Settle deposit today</button></form> <span class="hint">This posts the result to the ledger and makes the statement final.</span>{{end}}
{{if and $d.SettledOn (gt $d.Result 0)}}<form class="inline" method="post" action="/property/leases/{{$l.ID}}/deposit/refund"><button type="submit">Refund sent today</button></form>{{end}}{{end}}
{{if and (not $d.SettledOn) (ne $l.Status "ended")}}<p class="hint">The deposit is settled after the lease ends.</p>{{end}}{{end}}`
}
