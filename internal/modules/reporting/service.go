package reporting

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Policies gives a tenant's policy (pgpolicy.Source in the server). The
// gate reads its tenant and switches only.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// Auditor appends to the audit chain (*audit.Writer in the server).
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// SettingsReader reads a clinic's setting (*settings.Settings).
type SettingsReader interface {
	Get(ctx context.Context, tenantID, key string) (string, error)
}

// Audit actions, object type, outcomes and source of this module's events.
// Events carry ids and labels only: never a parameter's value or a row.
const (
	ActionRun    = "reporting.run"
	ActionExport = "reporting.export"
	ObjectReport = "report"
	Source       = "reporting"

	OutcomeAllowed   = "allowed"
	OutcomeTruncated = "truncated"
	OutcomeDenied    = "denied"
	OutcomeError     = "error"
)

// Service runs and exports reports for staff.
type Service struct {
	reg      *Registry
	policies Policies
	auditor  Auditor
	settings SettingsReader // nil: defaults
}

// ErrDeps is returned by New when a dependency is missing.
var ErrDeps = errors.New("reporting: missing dependency")

// New returns a Service. set may be nil, and then the defaults apply.
func New(reg *Registry, policies Policies, auditor Auditor, set SettingsReader) (*Service, error) {
	if reg == nil || policies == nil || auditor == nil {
		return nil, ErrDeps
	}
	return &Service{reg: reg, policies: policies, auditor: auditor, settings: set}, nil
}

func clientErr(c phiguard.Code) error { return &phiguard.ClientError{Code: c} }

// gate checks the actor before anything is read: a tenant and a user, not
// disabled, a known role, the tenant's own policy, and the second sign-in
// step when the tenant's mfa switch is Full. The same order as
// authz.Decide's rules a to d.
func (s *Service) gate(ctx context.Context, a authz.Actor) error {
	if a.TenantID == "" || a.UserID == "" {
		return clientErr(phiguard.ErrUnauthenticated)
	}
	if a.Disabled || !authz.KnownRole(a.Role) {
		return clientErr(phiguard.ErrForbidden)
	}
	p, err := s.policies.Policy(ctx, a.TenantID)
	if err != nil {
		return clientErr(phiguard.ErrInternal)
	}
	if p.Tenant.ID != a.TenantID {
		return clientErr(phiguard.ErrForbidden)
	}
	if p.Tenant.Switches.MFA == switches.Full && !a.MFAVerified {
		return clientErr(phiguard.ErrForbidden)
	}
	return nil
}

func hasRole(roles []authz.Role, r authz.Role) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

// maxRows is the clinic's row cap.
func (s *Service) maxRows(ctx context.Context, tenantID string) int {
	if s.settings == nil {
		return DefaultMaxRows
	}
	v, err := s.settings.Get(ctx, tenantID, SettingMaxRows)
	if err != nil {
		return DefaultMaxRows
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return DefaultMaxRows
	}
	return n
}

// mayExport reports whether a may export e: every role that runs a P0-only
// report; for a P1 or P2 report, only the roles in SettingExportRoles.
func (s *Service) mayExport(ctx context.Context, a authz.Actor, e entry) bool {
	if !hasRole(e.rep.Roles, a.Role) {
		return false
	}
	if e.maxClass == phiguard.P0 {
		return true
	}
	v := exportChoices[0]
	if s.settings != nil {
		if got, err := s.settings.Get(ctx, a.TenantID, SettingExportRoles); err == nil {
			v = got
		}
	}
	return parseRoles(v)[a.Role]
}

// ColumnInfo is a column as the window shows it.
type ColumnInfo struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// ParamInfo is a parameter as the window shows it.
type ParamInfo struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Enum     []string `json:"enum,omitempty"`
	Required bool     `json:"required"`
}

// Info describes a report the actor may run.
type Info struct {
	ID         string       `json:"id"`
	Title      string       `json:"title"`
	Kind       string       `json:"kind"`
	Columns    []ColumnInfo `json:"columns"`
	Params     []ParamInfo  `json:"params"`
	Exportable bool         `json:"exportable"`
}

// DashboardInfo is a dashboard with only the reports the actor may run.
type DashboardInfo struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Reports []string `json:"reports"`
}

func info(e entry, exportable bool) Info {
	out := Info{ID: e.rep.ID, Title: e.rep.Title, Kind: string(e.rep.Kind), Exportable: exportable,
		Columns: make([]ColumnInfo, 0, len(e.rep.Columns)), Params: make([]ParamInfo, 0, len(e.rep.Params))}
	for _, c := range e.rep.Columns {
		out.Columns = append(out.Columns, ColumnInfo{Key: c.Key, Label: c.Label})
	}
	for _, p := range e.rep.Params {
		out.Params = append(out.Params, ParamInfo{Key: p.Key, Label: p.Label, Kind: string(p.Kind),
			Enum: append([]string(nil), p.Enum...), Required: p.Required})
	}
	return out
}

// List returns the reports a may run. It names reports only, reads no
// records, and is not audited. The owning layer's Access is not run here:
// a report it refuses is listed and refused on run.
func (s *Service) List(ctx context.Context, a authz.Actor) ([]Info, error) {
	if err := s.gate(ctx, a); err != nil {
		return nil, err
	}
	out := []Info{}
	for _, e := range s.reg.entries() {
		if hasRole(e.rep.Roles, a.Role) {
			out = append(out, info(e, s.mayExport(ctx, a, e)))
		}
	}
	return out, nil
}

// Dashboards returns the dashboards holding at least one report a may run,
// each with those reports only.
func (s *Service) Dashboards(ctx context.Context, a authz.Actor) ([]DashboardInfo, error) {
	if err := s.gate(ctx, a); err != nil {
		return nil, err
	}
	out := []DashboardInfo{}
	for _, d := range s.reg.allDashboards() {
		var ids []string
		for _, id := range d.Reports {
			if e, ok := s.reg.get(id); ok && hasRole(e.rep.Roles, a.Role) {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			out = append(out, DashboardInfo{ID: d.ID, Title: d.Title, Reports: ids})
		}
	}
	return out, nil
}

// checkParams refuses unknown keys, missing required ones and values that
// do not fit their kind.
func checkParams(rep Report, in map[string]string) error {
	byKey := map[string]Param{}
	for _, p := range rep.Params {
		byKey[p.Key] = p
	}
	for k, v := range in {
		p, ok := byKey[k]
		if !ok {
			return clientErr(phiguard.ErrInvalid)
		}
		switch p.Kind {
		case ParamDate:
			if _, err := time.Parse("2006-01-02", v); err != nil {
				return clientErr(phiguard.ErrInvalid)
			}
		case ParamText:
			if !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxParamText {
				return clientErr(phiguard.ErrInvalid)
			}
		case ParamEnum:
			found := false
			for _, e := range p.Enum {
				if e == v {
					found = true
				}
			}
			if !found {
				return clientErr(phiguard.ErrInvalid)
			}
		}
	}
	for _, p := range rep.Params {
		if _, ok := in[p.Key]; p.Required && !ok {
			return clientErr(phiguard.ErrInvalid)
		}
	}
	return nil
}

// checkRows holds a result to its report's shape: the declared columns in
// order, every row as wide, at most limit rows, and for a metric one row of
// numbers.
func checkRows(rep Report, rows Rows, limit int) (Rows, error) {
	if len(rows.Columns) != len(rep.Columns) {
		return Rows{}, clientErr(phiguard.ErrInternal)
	}
	for i, c := range rep.Columns {
		if rows.Columns[i] != c.Key {
			return Rows{}, clientErr(phiguard.ErrInternal)
		}
	}
	for _, row := range rows.Values {
		if len(row) != len(rep.Columns) {
			return Rows{}, clientErr(phiguard.ErrInternal)
		}
	}
	if len(rows.Values) > limit {
		rows.Values = rows.Values[:limit]
		rows.Truncated = true
	}
	if rep.Kind == KindMetric {
		if len(rows.Values) > 1 {
			return Rows{}, clientErr(phiguard.ErrInternal)
		}
		for _, row := range rows.Values {
			for _, v := range row {
				if _, err := strconv.ParseFloat(v, 64); err != nil {
					return Rows{}, clientErr(phiguard.ErrInternal)
				}
			}
		}
	}
	if rows.Values == nil {
		rows.Values = [][]string{}
	}
	return rows, nil
}

// record writes one event; a failure is the internal code.
func (s *Service) record(ctx context.Context, a authz.Actor, action, objectID, outcome string) error {
	err := s.auditor.Record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: action,
		ObjectType: ObjectReport, ObjectID: objectID, Outcome: outcome, Source: Source})
	if err != nil {
		return clientErr(phiguard.ErrInternal)
	}
	return nil
}

// refuse audits a refusal and returns err; a failed audit write is the
// internal code. Without a tenant there is no chain to write to.
func (s *Service) refuse(ctx context.Context, a authz.Actor, action, objectID string, err error) error {
	if a.TenantID == "" {
		return err
	}
	outcome := OutcomeDenied
	switch phiguard.ClientOf(err).Code {
	case phiguard.ErrForbidden, phiguard.ErrNotFound, phiguard.ErrUnauthenticated:
	default:
		outcome = OutcomeError
	}
	if aerr := s.record(ctx, a, action, objectID, outcome); aerr != nil {
		return aerr
	}
	return err
}

// run does everything but the success audit: gate, lookup, role, the
// owning layer's Access, parameters, the owning module's Run, shape.
// export also demands that a may export the report.
func (s *Service) run(ctx context.Context, a authz.Actor, action, id string, params map[string]string, export bool) (Rows, error) {
	e, known := s.reg.get(id)
	objectID := ""
	if known {
		objectID = id // never write an unregistered id the caller typed
	}
	if err := s.gate(ctx, a); err != nil {
		return Rows{}, s.refuse(ctx, a, action, objectID, err)
	}
	if !known || !hasRole(e.rep.Roles, a.Role) {
		// Not found, not forbidden, so report ids cannot be probed.
		return Rows{}, s.refuse(ctx, a, action, objectID, clientErr(phiguard.ErrNotFound))
	}
	if export && !s.mayExport(ctx, a, e) {
		return Rows{}, s.refuse(ctx, a, action, objectID, clientErr(phiguard.ErrForbidden))
	}
	if e.rep.Access != nil {
		if err := e.rep.Access(ctx, a); err != nil {
			return Rows{}, s.refuse(ctx, a, action, objectID, phiguard.ClientOf(err))
		}
	}
	if params == nil {
		params = map[string]string{}
	}
	if err := checkParams(e.rep, params); err != nil {
		return Rows{}, s.refuse(ctx, a, action, objectID, err)
	}
	limit := s.maxRows(ctx, a.TenantID)
	rows, err := e.rep.Run(ctx, a, params, limit)
	if err != nil {
		return Rows{}, s.refuse(ctx, a, action, objectID, phiguard.ClientOf(err))
	}
	rows, err = checkRows(e.rep, rows, limit)
	if err != nil {
		return Rows{}, s.refuse(ctx, a, action, objectID, err)
	}
	return rows, nil
}

func outcomeOf(rows Rows) string {
	if rows.Truncated {
		return OutcomeTruncated
	}
	return OutcomeAllowed
}

// Run runs report id as a and audits it before returning any row.
func (s *Service) Run(ctx context.Context, a authz.Actor, id string, params map[string]string) (Rows, error) {
	rows, err := s.run(ctx, a, ActionRun, id, params, false)
	if err != nil {
		return Rows{}, err
	}
	if err := s.record(ctx, a, ActionRun, id, outcomeOf(rows)); err != nil {
		return Rows{}, err
	}
	return rows, nil
}

// Export runs report id as a and returns it as CSV. The export is audited
// before any byte is returned; a failed audit returns nothing. The CSV is
// built in memory and never stored.
func (s *Service) Export(ctx context.Context, a authz.Actor, id string, params map[string]string) ([]byte, error) {
	rows, err := s.run(ctx, a, ActionExport, id, params, true)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := writeCSV(&buf, rows); err != nil {
		return nil, s.refuse(ctx, a, ActionExport, id, clientErr(phiguard.ErrInternal))
	}
	if err := s.record(ctx, a, ActionExport, id, outcomeOf(rows)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
