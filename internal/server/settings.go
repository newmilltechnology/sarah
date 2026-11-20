package server

import (
	"context"
	"errors"
	"net/http"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// locked reports whether this install has locked the named switch.
func (s *server) locked(name string) bool {
	for _, l := range s.deps.LockedSettings {
		if l == "all" || l == name {
			return true
		}
	}
	return false
}

// lockedList is the locked switches, by name, for the Settings page.
func (s *server) lockedList() []string {
	out := []string{}
	for _, name := range switches.SwitchNames() {
		if s.locked(name) {
			out = append(out, name)
		}
	}
	return out
}

// mfaLowered reports whether the clinic has turned the second sign-in step
// off (its mfa switch lowered). A clinic marked HIPAA-covered can never
// lower it (switches.Change refuses), so this is only ever true for a clinic
// that is not.
func (s *server) mfaLowered(ctx context.Context, tenantID string) bool {
	if s.deps.Tenants == nil {
		return false
	}
	t, err := s.deps.Tenants.Get(ctx, tenantID)
	return err == nil && !t.HIPAACovered && t.Switches.MFA == switches.Lower
}

// --- module settings (internal/settings): every declared setting, per
// clinic, changed by an admin after MFA, locked ones refused, all audited.

func (s *server) moduleSettingsRoutes(mux *http.ServeMux) {
	if s.deps.Settings == nil {
		return
	}
	mux.HandleFunc("GET /v1/admin/settings", s.handleSettingsGet)
	mux.HandleFunc("POST /v1/admin/settings", s.handleSettingsPost)
}

type settingRowJSON struct {
	Key     string   `json:"key"`
	Module  string   `json:"module"`
	Label   string   `json:"label"`
	Help    string   `json:"help"`
	Kind    string   `json:"kind"`
	Value   string   `json:"value"`
	Default string   `json:"default"`
	Choices []string `json:"choices,omitempty"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
	Locked  bool     `json:"locked"`
}

func (s *server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	rows, err := s.deps.Settings.Rows(r.Context(), sess.TenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]settingRowJSON, 0, len(rows))
	for _, x := range rows {
		out = append(out, settingRowJSON{Key: x.Key, Module: x.Module(), Label: x.Label, Help: x.Help, Kind: string(x.Kind),
			Value: x.Value, Default: x.Default, Choices: x.Choices, Min: x.Min, Max: x.Max, Locked: x.Locked})
	}
	writeJSON(w, http.StatusOK, out)
}

type settingBody struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (s *server) handleSettingsPost(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	var body settingBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	ctx := r.Context()
	audit := func(action, outcome string) {
		if aerr := s.deps.Audit.Record(ctx, auditEventFor(sess.TenantID, sess.UserID, action, body.Key, outcome)); aerr != nil {
			s.logAttr(action, outcome, phiguard.ErrInternal)
		}
	}
	switch err := s.deps.Settings.Set(ctx, sess.TenantID, body.Key, body.Value, sess.UserID, s.now()); {
	case err == nil:
		audit("settings.change", "allow")
		writeNoContent(w)
	case errors.Is(err, settings.ErrLocked):
		audit("settings.locked", "deny")
		writeError(w, http.StatusForbidden, phiguard.ErrForbidden)
	case errors.Is(err, settings.ErrUnknown):
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
	case errors.Is(err, settings.ErrInvalid):
		audit("settings.change", "deny")
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
	default:
		audit("settings.change", "error")
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
	}
}

// auditEventFor is a setting's audit event: the key, never the value.
func auditEventFor(tenantID, actor, action, key, outcome string) audit.Event {
	return audit.Event{TenantID: tenantID, ActorUserID: actor, Action: action, ObjectType: "setting", ObjectID: key, Outcome: outcome, Source: "server"}
}
