package propapi

import (
	"net/http"

	"newmill-platform/internal/authz"
)

// --- lease end: the Arrears list and writing a balance off.

// ArrearsJSON is one ended lease that still owes.
type ArrearsJSON struct {
	Lease        LeaseJSON `json:"lease"`
	BalanceCents int64     `json:"balance_cents"`
}

func (a *api) arrearsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.Arrears(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]ArrearsJSON, 0, len(list))
	for _, e := range list {
		out = append(out, ArrearsJSON{Lease: leaseJSON(e.Lease), BalanceCents: e.Balance.Cents})
	}
	writeJSON(w, http.StatusOK, out)
}

// leaseWriteOff takes {"on": "YYYY-MM-DD"}, the date of the adjustment.
func (a *api) leaseWriteOff(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		On string `json:"on"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	on, ok := parseDate(in.On)
	if !ok {
		badRequest(w)
		return
	}
	c, err := a.svc.WriteOff(r.Context(), actor, id, on)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, chargeJSON(c))
}
