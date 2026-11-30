package construction

import (
	"context"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// HazardInput is one hazard on a check: a kind from the tap list, or a
// custom one.
type HazardInput struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Action   string `json:"action"`
}

// CheckInput is a safety check's fields.
type CheckInput struct {
	SiteID       string        `json:"site_id"`
	Date         string        `json:"date"`
	TalkHeld     bool          `json:"talk_held"`
	TalkTopic    string        `json:"talk_topic"`
	Incident     string        `json:"incident"`
	IncidentNote string        `json:"incident_note"`
	Hazards      []HazardInput `json:"hazards"`
}

func (s *Service) hazardOf(h HazardRow) (Hazard, error) {
	out := Hazard{ID: h.ID, TenantID: h.TenantID, CheckID: h.CheckID, SiteID: h.SiteID, Kind: h.Kind, Custom: h.Custom,
		Severity: h.Severity, Status: h.Status, ByID: h.ByID, CreatedAt: h.CreatedAt, ClearedBy: h.ClearedBy, ClearedAt: h.ClearedAt}
	if err := s.open("hazard", h.TenantID, h.ID, h.Sealed, &out.Action); err != nil {
		return Hazard{}, err
	}
	return out, nil
}

func (s *Service) checkOf(r CheckRow, hz []HazardRow) (Check, error) {
	out := Check{ID: r.ID, TenantID: r.TenantID, SiteID: r.SiteID, Date: r.Date, ByID: r.ByID, TalkHeld: r.TalkHeld,
		Incident: r.Incident, CreatedAt: r.CreatedAt, ReportNeeded: r.Incident != IncidentNone, Hazards: []Hazard{}}
	if err := s.open("check", r.TenantID, r.ID, r.Sealed, &out.Text); err != nil {
		return Check{}, err
	}
	for _, h := range hz {
		x, err := s.hazardOf(h)
		if err != nil {
			return Check{}, err
		}
		out.Hazards = append(out.Hazards, x)
	}
	return out, nil
}

// FileCheck saves a safety check and its hazards. Anyone on the crew may
// file one, to hold the morning check or to report a hazard or close call.
func (s *Service) FileCheck(ctx context.Context, a authz.Actor, in CheckInput) (Check, error) {
	if !s.crew(a) {
		return Check{}, s.refuse(ctx, a, ObjectCheck, "", ErrForbidden)
	}
	if !ids.IsUUID(in.SiteID) || !oneOf(in.Incident, Incidents) || len(in.Hazards) > MaxHazards ||
		!text(in.TalkTopic, MaxShort, false) || !text(in.IncidentNote, MaxLong, false) || (!in.TalkHeld && in.TalkTopic != "") {
		return Check{}, ErrInvalid
	}
	if err := s.dateOK(ctx, a.TenantID, in.Date); err != nil {
		return Check{}, err
	}
	if err := s.activeSite(ctx, a.TenantID, in.SiteID); err != nil {
		return Check{}, err
	}
	id, err := newID()
	if err != nil {
		return Check{}, err
	}
	now := s.now()
	hz := make([]HazardRow, 0, len(in.Hazards))
	for i, h := range in.Hazards {
		h.Kind = strings.TrimSpace(h.Kind)
		if !text(h.Kind, MaxHazard, true) || !oneOf(h.Severity, Severities) || !text(h.Action, MaxLong, false) {
			return Check{}, ErrInvalid
		}
		hid, err := newID()
		if err != nil {
			return Check{}, err
		}
		row := HazardRow{ID: hid, TenantID: a.TenantID, CheckID: id, SiteID: in.SiteID, Kind: h.Kind, Custom: !oneOf(h.Kind, Hazards), Position: i,
			Severity: h.Severity, Status: HazardPresent, ByID: a.UserID, CreatedAt: now}
		if h.Action != "" {
			if row.Sealed, err = s.seal("hazard", a.TenantID, hid, h.Action); err != nil {
				return Check{}, err
			}
		}
		hz = append(hz, row)
	}
	sealed, err := s.seal("check", a.TenantID, id, CheckText{TalkTopic: in.TalkTopic, IncidentNote: in.IncidentNote})
	if err != nil {
		return Check{}, err
	}
	r := CheckRow{ID: id, TenantID: a.TenantID, SiteID: in.SiteID, Date: in.Date, ByID: a.UserID, TalkHeld: in.TalkHeld,
		Incident: in.Incident, Sealed: sealed, CreatedAt: now}
	if err := s.write(ctx, a, ObjectCheck, ActCreate, id, func(e auditEvent) error { return s.d.Store.InsertCheck(ctx, r, hz, e) }); err != nil {
		return Check{}, err
	}
	return s.checkOf(r, hz)
}

// Check returns one safety check with its hazards. Crew.
func (s *Service) Check(ctx context.Context, a authz.Actor, id string) (Check, error) {
	if !s.crew(a) {
		return Check{}, s.refuse(ctx, a, ObjectCheck, idOrEmpty(id), ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return Check{}, ErrNotFound
	}
	r, hz, err := s.d.Store.GetCheck(ctx, a.TenantID, id)
	if err == ErrNotFound {
		return Check{}, ErrNotFound
	}
	if err != nil {
		return Check{}, ErrInternal
	}
	if err := s.record(ctx, a, ObjectCheck, ActView, id, OutcomeAllowed); err != nil {
		return Check{}, err
	}
	return s.checkOf(r, hz)
}

// Checks lists safety checks, newest first, without their hazards. Crew.
func (s *Service) Checks(ctx context.Context, a authz.Actor, siteID, from, to string) ([]Check, error) {
	if !s.crew(a) {
		return nil, s.refuse(ctx, a, ObjectCheck, "", ErrForbidden)
	}
	if !validOptionalID(siteID) || !validFilterDate(from) || !validFilterDate(to) {
		return nil, ErrInvalid
	}
	rows, err := s.d.Store.Checks(ctx, a.TenantID, siteID, from, to, MaxListLimit)
	if err != nil {
		return nil, ErrInternal
	}
	out := []Check{}
	for _, r := range rows {
		c, err := s.checkOf(r, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := s.record(ctx, a, ObjectCheck, ActList, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// ClearHazard marks a hazard gone. The office, whoever reported it, and the
// site's supervisors and safety representatives may clear it.
func (s *Service) ClearHazard(ctx context.Context, a authz.Actor, id string) (Hazard, error) {
	if !s.crew(a) {
		return Hazard{}, s.refuse(ctx, a, ObjectHazard, idOrEmpty(id), ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return Hazard{}, ErrNotFound
	}
	h, err := s.d.Store.GetHazard(ctx, a.TenantID, id)
	if err == ErrNotFound {
		return Hazard{}, ErrNotFound
	}
	if err != nil {
		return Hazard{}, ErrInternal
	}
	allowed := s.office(a) || h.ByID == a.UserID
	if !allowed {
		site, err := s.getSite(ctx, a.TenantID, h.SiteID)
		if err != nil && err != ErrNotFound {
			return Hazard{}, err
		}
		allowed = err == nil && isLead(site, a.UserID)
	}
	if !allowed {
		return Hazard{}, s.refuse(ctx, a, ObjectHazard, id, ErrForbidden)
	}
	if h.Status != HazardPresent {
		return Hazard{}, ErrConflict
	}
	at := s.now()
	if err := s.write(ctx, a, ObjectHazard, ActClear, id, func(e auditEvent) error {
		return s.d.Store.ClearHazard(ctx, a.TenantID, id, a.UserID, at, e)
	}); err != nil {
		return Hazard{}, err
	}
	h.Status, h.ClearedBy, h.ClearedAt = HazardCleared, a.UserID, &at
	return s.hazardOf(h)
}

// MayReadCheck lets the crew see a check's incident reports and photos.
func (s *Service) MayReadCheck(ctx context.Context, a authz.Actor, id string) error {
	if !s.crew(a) {
		return ErrForbidden
	}
	return s.CheckExists(ctx, a.TenantID, id)
}

// CheckExists is the forms owner check for a check's incident reports.
func (s *Service) CheckExists(ctx context.Context, tenantID, id string) error {
	if !ids.IsUUID(id) {
		return ErrNotFound
	}
	_, _, err := s.d.Store.GetCheck(ctx, tenantID, id)
	if err == ErrNotFound {
		return ErrNotFound
	}
	if err != nil {
		return ErrInternal
	}
	return nil
}
