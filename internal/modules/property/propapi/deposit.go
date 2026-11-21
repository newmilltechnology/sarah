package propapi

import (
	"net/http"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property/propsvc"
)

// --- the move-out deposit statement.

// DepositItemJSON is one itemized deduction.
type DepositItemJSON struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	AmountCents int64  `json:"amount_cents"`
	Voided      bool   `json:"voided"`
}

// DepositJSON is a lease's deposit statement. ResultCents above zero is a
// refund due, below zero still owed. SettledOn is empty until settled.
type DepositJSON struct {
	Lease           LeaseJSON         `json:"lease"`
	Items           []DepositItemJSON `json:"items"`
	HeldCents       int64             `json:"held_cents"`
	DeductionsCents int64             `json:"deductions_cents"`
	BalanceCents    int64             `json:"balance_cents"`
	ResultCents     int64             `json:"result_cents"`
	SettledOn       string            `json:"settled_on,omitempty"`
}

func depositJSON(d propsvc.DepositStatement) DepositJSON {
	out := DepositJSON{Lease: leaseJSON(d.Lease), Items: make([]DepositItemJSON, 0, len(d.Items)), HeldCents: d.Held.Cents,
		DeductionsCents: d.Deductions.Cents, BalanceCents: d.Balance.Cents, ResultCents: d.Result.Cents}
	for _, it := range d.Items {
		out.Items = append(out.Items, DepositItemJSON{ID: it.ID, Description: it.Description, AmountCents: it.Amount.Cents, Voided: it.Voided})
	}
	if d.Settlement != nil {
		out.SettledOn = formatDate(d.Settlement.SettledOn)
	}
	return out
}

func (a *api) depositGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := a.svc.Deposit(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, depositJSON(d))
}

// depositItemAdd takes {"description": "...", "amount_cents": 12500}.
func (a *api) depositItemAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Description string `json:"description"`
		AmountCents int64  `json:"amount_cents"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	it, err := a.svc.AddDepositItem(r.Context(), actor, id, in.Description, payments.Dollars(in.AmountCents))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, DepositItemJSON{ID: it.ID, Description: it.Description, AmountCents: it.Amount.Cents})
}

func (a *api) depositItemVoid(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct{}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if err := a.svc.VoidDepositItem(r.Context(), actor, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// depositSettle and depositRefund take {"on": "YYYY-MM-DD"}.
func (a *api) depositSettle(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, on, ok := pathIDAndDate(w, r)
	if !ok {
		return
	}
	d, err := a.svc.SettleDeposit(r.Context(), actor, id, on)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, depositJSON(d))
}

func (a *api) depositRefund(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, on, ok := pathIDAndDate(w, r)
	if !ok {
		return
	}
	c, err := a.svc.RecordDepositRefund(r.Context(), actor, id, on)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, chargeJSON(c))
}

// pathIDAndDate reads the path id and a {"on": "YYYY-MM-DD"} body.
func pathIDAndDate(w http.ResponseWriter, r *http.Request) (string, time.Time, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return "", time.Time{}, false
	}
	var in struct {
		On string `json:"on"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return "", time.Time{}, false
	}
	on, ok := parseDate(in.On)
	if !ok {
		badRequest(w)
		return "", time.Time{}, false
	}
	return id, on, true
}
