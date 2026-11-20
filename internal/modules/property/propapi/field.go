package propapi

import (
	"net/http"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// --- field workers: a maintenance tech's or vendor user's own jobs.

// JobJSON is a job as a field worker sees it: the repair and where it is,
// never the resident.
type JobJSON struct {
	ID             string    `json:"id"`
	Category       string    `json:"category"`
	Priority       string    `json:"priority"`
	Summary        string    `json:"summary"`
	Details        string    `json:"details"`
	Status         string    `json:"status"`
	Emergency      bool      `json:"emergency"`
	ScheduledFor   string    `json:"scheduled_for,omitempty"`
	ClosedAt       string    `json:"closed_at,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UnitLabel      string    `json:"unit_label"`
	PropertyName   string    `json:"property_name"`
	Street         string    `json:"street"`
	City           string    `json:"city"`
	Region         string    `json:"region,omitempty"`
	PostalCode     string    `json:"postal_code,omitempty"`
	AssignedToUser bool      `json:"assigned_to_me"`
}

func jobJSON(j propsvc.Job) JobJSON {
	return JobJSON{ID: j.ID, Category: string(j.Category), Priority: string(j.Priority), Summary: j.Summary, Details: j.Details,
		Status: string(j.Status), Emergency: j.Emergency, ScheduledFor: formatDatePtr(j.ScheduledFor), ClosedAt: formatDatePtr(j.ClosedAt),
		CreatedAt: j.CreatedAt, UnitLabel: j.UnitLabel, PropertyName: j.PropertyName, Street: j.Street, City: j.City,
		Region: j.Region, PostalCode: j.PostalCode, AssignedToUser: j.AssignedToUser}
}

func (a *api) jobsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.MyJobs(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]JobJSON, 0, len(list))
	for _, j := range list {
		out = append(out, jobJSON(j))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) jobGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := a.svc.MyJob(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, jobJSON(j))
}

func (a *api) jobMove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		To string `json:"to"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	j, err := a.svc.MoveMyJob(r.Context(), actor, id, property.RequestStatus(in.To))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, jobJSON(j))
}

// --- vendor members: the administrator links vendor-role users to vendors.

func (a *api) vendorMembers(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := a.svc.VendorMembers(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if list == nil {
		list = []string{}
	}
	writeJSON(w, http.StatusOK, map[string][]string{"user_ids": list})
}

func (a *api) vendorMemberAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		UserID string `json:"user_id"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if err := a.svc.AddVendorMember(r.Context(), actor, id, in.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) vendorMemberRemove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if !readJSON(w, r, smallBody, &struct{}{}) {
		return
	}
	if err := a.svc.RemoveVendorMember(r.Context(), actor, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
