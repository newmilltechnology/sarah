// Package reporting is the neutral reporting base module: report
// definitions, dashboards made of them, and CSV export (plan v2,
// 2026-11-22; API approved by core 2026-11-23).
//
// Reporting holds no data and owns no queries. Each feature module that
// wants reports gets the Registry from the module context and adds its own
// Report, whose Run calls that module's own service as the signed-in actor,
// so the service's own policy and audit run on every row. This package
// imports no feature module, no database driver and no store; a test keeps
// it that way.
//
// A column's sensitivity class comes from phiguard, never from the module
// that registers it: an unregistered field counts as P3 and is refused. P3
// is refused outright. A P2 column needs the owning layer's own Access rule.
package reporting

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// ServiceName is the name the module publishes its *Registry under.
const ServiceName = "reporting"

// Kind is the shape of a report's result.
type Kind string

const (
	// KindTable is rows and columns.
	KindTable Kind = "table"
	// KindMetric is one row of numbers: a dashboard tile.
	KindMetric Kind = "metric"
)

// ParamKind is how a report parameter is read.
type ParamKind string

const (
	ParamDate ParamKind = "date" // YYYY-MM-DD
	ParamText ParamKind = "text" // up to MaxParamText characters
	ParamEnum ParamKind = "enum" // one of Param.Enum
)

// Limits on what a report declares.
const (
	MaxColumns   = 40
	MaxParams    = 10
	MaxParamText = 200
)

// Column is one column of a report.
type Column struct {
	// Key is the CSV header and the JSON key.
	Key string
	// Field is the phiguard field name; the column's class is
	// phiguard.ClassOf(Field).
	Field string
	// Label is the column's words on screen.
	Label string
}

// Param is one input a report takes.
type Param struct {
	Key      string
	Label    string
	Kind     ParamKind
	Enum     []string
	Required bool
}

// Rows is a report's result: values already formatted as text, one slice
// per row, in the order of Columns.
type Rows struct {
	Columns   []string
	Values    [][]string
	Truncated bool
}

// RunFunc runs a report as actor a. It must call the owning module's own
// actor-scoped service, never read tables, and return at most limit rows
// (Truncated set when there were more).
type RunFunc func(ctx context.Context, a authz.Actor, params map[string]string, limit int) (Rows, error)

// Report is one report a module registers.
type Report struct {
	// ID is "<module>.<name>"; its module part must equal Module.
	ID     string
	Module string
	Title  string
	Kind   Kind
	// Columns in order. Every Field must be registered with phiguard.
	Columns []Column
	Params  []Param
	// Roles may run the report; at least one, every one a known role.
	Roles []authz.Role
	Run   RunFunc
	// Access is the owning layer's own rule, required for a report with a
	// P2 column and refused on any other. It runs after reporting's own
	// gate and before Run.
	Access func(ctx context.Context, a authz.Actor) error
}

// Dashboard is a set of metric reports shown together.
type Dashboard struct {
	ID      string // "<module>.<name>"
	Module  string
	Title   string
	Reports []string // metric report ids, registered before the dashboard
}

var (
	// ErrBadReport is returned by Add and AddDashboard for a definition the
	// registry refuses. Nothing is added.
	ErrBadReport = errors.New("reporting: bad report definition")
	// ErrClosed is returned by Add and AddDashboard once the wiring is done.
	ErrClosed = errors.New("reporting: registry is closed")
)

var (
	idRE  = regexp.MustCompile(`^([a-z][a-z0-9]{1,30})\.[a-z][a-z0-9_]{0,40}$`)
	keyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// entry is a registered report and the highest class among its columns.
type entry struct {
	rep      Report
	maxClass phiguard.Class
}

// Registry holds every report and dashboard of a build. Modules add to it
// in their Data hooks; the reporting module closes it in its Jobs hook,
// after every Data hook has run. It is safe for concurrent use.
type Registry struct {
	mu         sync.RWMutex
	reports    map[string]entry
	dashboards map[string]Dashboard
	closed     bool
}

// NewRegistry returns an empty, open Registry.
func NewRegistry() *Registry {
	return &Registry{reports: map[string]entry{}, dashboards: map[string]Dashboard{}}
}

// Close ends registration: Add and AddDashboard are refused from then on.
func (r *Registry) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

// checkID reports whether id is "<module>.<name>" with module as its part.
func checkID(id, module string) bool {
	m := idRE.FindStringSubmatch(id)
	return m != nil && m[1] == module
}

// Add registers one report. See the package comment for what is refused.
func (r *Registry) Add(rep Report) error {
	maxClass, err := validate(rep)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	if _, dup := r.reports[rep.ID]; dup {
		return ErrBadReport
	}
	rep.Columns = append([]Column(nil), rep.Columns...)
	rep.Params = append([]Param(nil), rep.Params...)
	rep.Roles = append([]authz.Role(nil), rep.Roles...)
	r.reports[rep.ID] = entry{rep: rep, maxClass: maxClass}
	return nil
}

// validate checks a report and returns the highest class of its columns.
func validate(rep Report) (phiguard.Class, error) {
	if !checkID(rep.ID, rep.Module) || rep.Title == "" || rep.Run == nil {
		return 0, ErrBadReport
	}
	if rep.Kind != KindTable && rep.Kind != KindMetric {
		return 0, ErrBadReport
	}
	if len(rep.Columns) == 0 || len(rep.Columns) > MaxColumns || len(rep.Params) > MaxParams {
		return 0, ErrBadReport
	}
	if len(rep.Roles) == 0 {
		return 0, ErrBadReport
	}
	for _, role := range rep.Roles {
		if !authz.KnownRole(role) {
			return 0, ErrBadReport
		}
	}
	maxClass := phiguard.P0
	seen := map[string]bool{}
	for _, c := range rep.Columns {
		if !keyRE.MatchString(c.Key) || seen[c.Key] || c.Label == "" {
			return 0, ErrBadReport
		}
		seen[c.Key] = true
		class, ok := phiguard.ClassOf(c.Field)
		if !ok || class >= phiguard.P3 || class < phiguard.P0 {
			return 0, ErrBadReport
		}
		if class > maxClass {
			maxClass = class
		}
	}
	if (maxClass == phiguard.P2) != (rep.Access != nil) {
		return 0, ErrBadReport
	}
	seen = map[string]bool{}
	for _, p := range rep.Params {
		if !keyRE.MatchString(p.Key) || seen[p.Key] || p.Label == "" {
			return 0, ErrBadReport
		}
		seen[p.Key] = true
		switch p.Kind {
		case ParamDate, ParamText:
			if len(p.Enum) != 0 {
				return 0, ErrBadReport
			}
		case ParamEnum:
			if len(p.Enum) == 0 {
				return 0, ErrBadReport
			}
			for _, v := range p.Enum {
				if v == "" || len(v) > MaxParamText {
					return 0, ErrBadReport
				}
			}
		default:
			return 0, ErrBadReport
		}
	}
	return maxClass, nil
}

// AddDashboard registers a dashboard of metric reports already added.
func (r *Registry) AddDashboard(d Dashboard) error {
	if !checkID(d.ID, d.Module) || d.Title == "" || len(d.Reports) == 0 {
		return ErrBadReport
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	if _, dup := r.dashboards[d.ID]; dup {
		return ErrBadReport
	}
	seen := map[string]bool{}
	for _, id := range d.Reports {
		e, ok := r.reports[id]
		if !ok || e.rep.Kind != KindMetric || seen[id] {
			return ErrBadReport
		}
		seen[id] = true
	}
	d.Reports = append([]string(nil), d.Reports...)
	r.dashboards[d.ID] = d
	return nil
}

// get returns the registered report id.
func (r *Registry) get(id string) (entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.reports[id]
	return e, ok
}

// entries returns every report, sorted by id.
func (r *Registry) entries() []entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]entry, 0, len(r.reports))
	for _, e := range r.reports {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rep.ID < out[j].rep.ID })
	return out
}

// allDashboards returns every dashboard, sorted by id.
func (r *Registry) allDashboards() []Dashboard {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Dashboard, 0, len(r.dashboards))
	for _, d := range r.dashboards {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
