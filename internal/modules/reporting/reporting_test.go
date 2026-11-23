package reporting

import (
	"context"
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Synthetic fields, registered for these tests only.
const (
	fCount = "reporting_test.count" // P0
	fName  = "reporting_test.name"  // P1
	fDx    = "reporting_test.dx"    // P2
	fNote  = "reporting_test.note"  // P3
)

func init() {
	phiguard.Register(fCount, phiguard.P0)
	phiguard.Register(fName, phiguard.P1)
	phiguard.Register(fDx, phiguard.P2)
	phiguard.Register(fNote, phiguard.P3)
}

const (
	tenantA = "11111111-1111-4111-8111-111111111111"
	tenantB = "22222222-2222-4222-8222-222222222222"
	userA   = "33333333-3333-4333-8333-333333333333"
)

type fakePolicies struct {
	mfa switches.Level
	err error
}

func (f fakePolicies) Policy(_ context.Context, tenantID string) (authz.Policy, error) {
	if f.err != nil {
		return authz.Policy{}, f.err
	}
	s := switches.Defaults()
	s.MFA = f.mfa
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, Switches: s}}, nil
}

type fakeAuditor struct {
	events []audit.Event
	err    error
}

func (f *fakeAuditor) Record(_ context.Context, e audit.Event) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, e)
	return nil
}

type fakeSettings map[string]string

func (f fakeSettings) Get(_ context.Context, _, key string) (string, error) {
	v, ok := f[key]
	if !ok {
		for _, d := range Settings() {
			if d.Key == key {
				return d.Default, nil
			}
		}
		return "", errors.New("unknown")
	}
	return v, nil
}

func actor(role authz.Role) authz.Actor {
	return authz.Actor{TenantID: tenantA, UserID: userA, Role: role, MFAVerified: true}
}

func noop(context.Context, authz.Actor, map[string]string, int) (Rows, error) {
	return Rows{Columns: []string{"n"}, Values: [][]string{{"1"}}}, nil
}

func metric(id string) Report {
	mod := strings.SplitN(id, ".", 2)[0]
	return Report{ID: id, Module: mod, Title: "SYNTH count", Kind: KindMetric,
		Columns: []Column{{Key: "n", Field: fCount, Label: "Count"}},
		Roles:   []authz.Role{authz.RoleAdmin, authz.RoleFrontDesk}, Run: noop}
}

// people is a P1 table: a name per row, as an owning service would return
// for the actor it was given.
func people(rows [][]string, seen *authz.Actor) Report {
	return Report{ID: "customers.people", Module: "customers", Title: "SYNTH people", Kind: KindTable,
		Columns: []Column{{Key: "name", Field: fName, Label: "Name"}},
		Params:  []Param{{Key: "since", Label: "Since", Kind: ParamDate}, {Key: "status", Label: "Status", Kind: ParamEnum, Enum: []string{"active", "closed"}}},
		Roles:   []authz.Role{authz.RoleAdmin, authz.RoleFrontDesk},
		Run: func(_ context.Context, a authz.Actor, _ map[string]string, limit int) (Rows, error) {
			if seen != nil {
				*seen = a
			}
			return Rows{Columns: []string{"name"}, Values: rows}, nil
		}}
}

func newSvc(t *testing.T, reg *Registry, set SettingsReader) (*Service, *fakeAuditor) {
	t.Helper()
	aud := &fakeAuditor{}
	svc, err := New(reg, fakePolicies{}, aud, set)
	if err != nil {
		t.Fatal(err)
	}
	return svc, aud
}

func codeOf(err error) phiguard.Code {
	if err == nil {
		return ""
	}
	return phiguard.ClientOf(err).Code
}

func TestAddRefuses(t *testing.T) {
	access := func(context.Context, authz.Actor) error { return nil }
	cases := map[string]func(*Report){
		"bad id":            func(r *Report) { r.ID = "Customers.People" },
		"module mismatch":   func(r *Report) { r.Module = "payments" },
		"no title":          func(r *Report) { r.Title = "" },
		"no run":            func(r *Report) { r.Run = nil },
		"bad kind":          func(r *Report) { r.Kind = "chart" },
		"no columns":        func(r *Report) { r.Columns = nil },
		"no roles":          func(r *Report) { r.Roles = nil },
		"unknown role":      func(r *Report) { r.Roles = []authz.Role{"owner"} },
		"unregistered":      func(r *Report) { r.Columns = []Column{{Key: "x", Field: "reporting_test.unregistered", Label: "X"}} },
		"P3 column":         func(r *Report) { r.Columns = []Column{{Key: "x", Field: fNote, Label: "X"}}; r.Access = access },
		"P2 without access": func(r *Report) { r.Columns = []Column{{Key: "x", Field: fDx, Label: "X"}} },
		"access on P1":      func(r *Report) { r.Access = access },
		"dup column":        func(r *Report) { r.Columns = append(r.Columns, r.Columns[0]) },
		"bad column key":    func(r *Report) { r.Columns[0].Key = "Name" },
		"enum no values":    func(r *Report) { r.Params[1].Enum = nil },
		"bad param kind":    func(r *Report) { r.Params[0].Kind = "number" },
	}
	for name, mutate := range cases {
		rep := people(nil, nil)
		rep.Columns = append([]Column(nil), rep.Columns...)
		rep.Params = append([]Param(nil), rep.Params...)
		mutate(&rep)
		if err := NewRegistry().Add(rep); !errors.Is(err, ErrBadReport) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// A P2 column with the owning layer's Access is accepted.
	p2 := people(nil, nil)
	p2.Columns = []Column{{Key: "dx", Field: fDx, Label: "Code"}}
	p2.Access = access
	if err := NewRegistry().Add(p2); err != nil {
		t.Errorf("P2 with access: %v", err)
	}
}

func TestDuplicateAndClosed(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(metric("scheduling.count")); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(metric("scheduling.count")); !errors.Is(err, ErrBadReport) {
		t.Errorf("duplicate: %v", err)
	}
	if err := reg.Add(people(nil, nil)); err != nil {
		t.Fatal(err)
	}
	if err := reg.AddDashboard(Dashboard{ID: "scheduling.home", Module: "scheduling", Title: "SYNTH", Reports: []string{"customers.people"}}); !errors.Is(err, ErrBadReport) {
		t.Errorf("table on a dashboard: %v", err)
	}
	if err := reg.AddDashboard(Dashboard{ID: "scheduling.home", Module: "scheduling", Title: "SYNTH", Reports: []string{"scheduling.none"}}); !errors.Is(err, ErrBadReport) {
		t.Errorf("unknown report on a dashboard: %v", err)
	}
	if err := reg.AddDashboard(Dashboard{ID: "scheduling.home", Module: "scheduling", Title: "SYNTH", Reports: []string{"scheduling.count"}}); err != nil {
		t.Fatal(err)
	}
	reg.Close()
	if err := reg.Add(metric("payments.count")); !errors.Is(err, ErrClosed) {
		t.Errorf("after close: %v", err)
	}
	if err := reg.AddDashboard(Dashboard{ID: "payments.home", Module: "payments", Title: "SYNTH", Reports: []string{"scheduling.count"}}); !errors.Is(err, ErrClosed) {
		t.Errorf("dashboard after close: %v", err)
	}
}

func TestNewNeedsDeps(t *testing.T) {
	if _, err := New(nil, fakePolicies{}, &fakeAuditor{}, nil); !errors.Is(err, ErrDeps) {
		t.Error(err)
	}
	if _, err := New(NewRegistry(), nil, &fakeAuditor{}, nil); !errors.Is(err, ErrDeps) {
		t.Error(err)
	}
	if _, err := New(NewRegistry(), fakePolicies{}, nil, nil); !errors.Is(err, ErrDeps) {
		t.Error(err)
	}
}

func TestGate(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(metric("scheduling.count")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		a      authz.Actor
		pol    fakePolicies
		code   phiguard.Code
		events int
	}{
		{"no tenant", authz.Actor{UserID: userA, Role: authz.RoleAdmin}, fakePolicies{}, phiguard.ErrUnauthenticated, 0},
		{"no user", authz.Actor{TenantID: tenantA, Role: authz.RoleAdmin}, fakePolicies{}, phiguard.ErrUnauthenticated, 1},
		{"disabled", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleAdmin, Disabled: true, MFAVerified: true}, fakePolicies{}, phiguard.ErrForbidden, 1},
		{"unknown role", authz.Actor{TenantID: tenantA, UserID: userA, Role: "owner", MFAVerified: true}, fakePolicies{}, phiguard.ErrForbidden, 1},
		{"mfa full, unverified", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleAdmin}, fakePolicies{}, phiguard.ErrForbidden, 1},
		{"policy fails", actor(authz.RoleAdmin), fakePolicies{err: errors.New("db")}, phiguard.ErrInternal, 1},
	}
	for _, c := range cases {
		aud := &fakeAuditor{}
		svc, _ := New(reg, c.pol, aud, nil)
		_, err := svc.Run(context.Background(), c.a, "scheduling.count", nil)
		if codeOf(err) != c.code {
			t.Errorf("%s: code %q", c.name, codeOf(err))
		}
		if len(aud.events) != c.events {
			t.Errorf("%s: %d events", c.name, len(aud.events))
		}
		for _, e := range aud.events {
			if e.Outcome == OutcomeAllowed {
				t.Errorf("%s: allowed event", c.name)
			}
		}
	}
	// mfa lowered: an unverified actor gets through.
	svc, _ := New(reg, fakePolicies{mfa: switches.Lower}, &fakeAuditor{}, nil)
	if _, err := svc.Run(context.Background(), authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleAdmin}, "scheduling.count", nil); err != nil {
		t.Errorf("mfa lower: %v", err)
	}
}

// crossTenant answers with a policy for another tenant.
type crossTenant struct{}

func (crossTenant) Policy(context.Context, string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantB}}, nil
}

func TestCrossTenant(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(metric("scheduling.count")); err != nil {
		t.Fatal(err)
	}
	svc, _ := New(reg, crossTenant{}, &fakeAuditor{}, nil)
	if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "scheduling.count", nil); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("got %v", err)
	}
}

func TestRunPassesActorAndAudits(t *testing.T) {
	reg := NewRegistry()
	var seen authz.Actor
	if err := reg.Add(people([][]string{{"SYNTH Ada"}, {"SYNTH Bo"}}, &seen)); err != nil {
		t.Fatal(err)
	}
	svc, aud := newSvc(t, reg, nil)
	a := actor(authz.RoleFrontDesk)
	rows, err := svc.Run(context.Background(), a, "customers.people", map[string]string{"since": "2026-01-01", "status": "active"})
	if err != nil {
		t.Fatal(err)
	}
	if seen != a {
		t.Errorf("Run got actor %+v", seen)
	}
	if len(rows.Values) != 2 || rows.Truncated {
		t.Errorf("rows %+v", rows)
	}
	if len(aud.events) != 1 {
		t.Fatalf("%d events", len(aud.events))
	}
	e := aud.events[0]
	if e.Action != ActionRun || e.ObjectType != ObjectReport || e.ObjectID != "customers.people" || e.Outcome != OutcomeAllowed ||
		e.Source != Source || e.TenantID != tenantA || e.ActorUserID != userA {
		t.Errorf("event %+v", e)
	}
	// No parameter value and no row reaches the audit event.
	for _, f := range []string{e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Source} {
		if strings.Contains(f, "SYNTH") || strings.Contains(f, "2026-01-01") || strings.Contains(f, "active") {
			t.Errorf("event carries content: %q", f)
		}
	}
}

func TestRoleAndUnknownAreNotFound(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(people(nil, nil)); err != nil {
		t.Fatal(err)
	}
	svc, aud := newSvc(t, reg, nil)
	if _, err := svc.Run(context.Background(), actor(authz.RoleClinician), "customers.people", nil); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("role: %v", err)
	}
	if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.made_up", nil); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("unknown: %v", err)
	}
	if len(aud.events) != 2 || aud.events[0].ObjectID != "customers.people" || aud.events[1].ObjectID != "" {
		t.Errorf("events %+v", aud.events)
	}
	for _, e := range aud.events {
		if e.Outcome != OutcomeDenied {
			t.Errorf("outcome %q", e.Outcome)
		}
	}
}

func TestParams(t *testing.T) {
	reg := NewRegistry()
	rep := people(nil, nil)
	rep.Params = append(rep.Params, Param{Key: "q", Label: "Search", Kind: ParamText, Required: true})
	if err := reg.Add(rep); err != nil {
		t.Fatal(err)
	}
	svc, _ := newSvc(t, reg, nil)
	bad := []map[string]string{
		{},                                // required missing
		{"q": "x", "other": "1"},          // unknown key
		{"q": "x", "since": "01/02/2026"}, // bad date
		{"q": "x", "status": "pending"},   // not in enum
		{"q": strings.Repeat("x", MaxParamText+1)}, // too long
		{"q": "\xff"}, // not UTF-8
	}
	for i, p := range bad {
		if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.people", p); codeOf(err) != phiguard.ErrInvalid {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.people", map[string]string{"q": "x"}); err != nil {
		t.Errorf("good: %v", err)
	}
}

func TestTruncationAndShape(t *testing.T) {
	reg := NewRegistry()
	var gotLimit int
	rep := people(nil, nil)
	rep.Run = func(_ context.Context, _ authz.Actor, _ map[string]string, limit int) (Rows, error) {
		gotLimit = limit
		return Rows{Columns: []string{"name"}, Values: [][]string{{"SYNTH 1"}, {"SYNTH 2"}, {"SYNTH 3"}}}, nil
	}
	if err := reg.Add(rep); err != nil {
		t.Fatal(err)
	}
	wrong := metric("payments.bad")
	wrong.Run = func(context.Context, authz.Actor, map[string]string, int) (Rows, error) {
		return Rows{Columns: []string{"other"}, Values: [][]string{{"1"}}}, nil
	}
	notNumber := metric("payments.text")
	notNumber.Run = func(context.Context, authz.Actor, map[string]string, int) (Rows, error) {
		return Rows{Columns: []string{"n"}, Values: [][]string{{"SYNTH"}}}, nil
	}
	for _, r := range []Report{wrong, notNumber} {
		if err := reg.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	svc, aud := newSvc(t, reg, fakeSettings{SettingMaxRows: "2"})
	rows, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.people", nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotLimit != 2 || len(rows.Values) != 2 || !rows.Truncated || aud.events[0].Outcome != OutcomeTruncated {
		t.Errorf("limit %d rows %+v events %+v", gotLimit, rows, aud.events)
	}
	for _, id := range []string{"payments.bad", "payments.text"} {
		if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), id, nil); codeOf(err) != phiguard.ErrInternal {
			t.Errorf("%s: %v", id, err)
		}
	}
	if last := aud.events[len(aud.events)-1]; last.Outcome != OutcomeError {
		t.Errorf("last outcome %q", last.Outcome)
	}
}

func TestServiceRefusalPassesThrough(t *testing.T) {
	reg := NewRegistry()
	rep := people(nil, nil)
	rep.Run = func(context.Context, authz.Actor, map[string]string, int) (Rows, error) {
		return Rows{}, &phiguard.ClientError{Code: phiguard.ErrForbidden}
	}
	if err := reg.Add(rep); err != nil {
		t.Fatal(err)
	}
	svc, aud := newSvc(t, reg, nil)
	if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.people", nil); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("got %v", err)
	}
	if aud.events[0].Outcome != OutcomeDenied {
		t.Errorf("outcome %q", aud.events[0].Outcome)
	}
}

func TestAccessRunsBeforeRun(t *testing.T) {
	reg := NewRegistry()
	ran := false
	rep := Report{ID: "clinical.codes", Module: "clinical", Title: "SYNTH codes", Kind: KindTable,
		Columns: []Column{{Key: "dx", Field: fDx, Label: "Code"}}, Roles: []authz.Role{authz.RoleAdmin},
		Access: func(context.Context, authz.Actor) error { return &phiguard.ClientError{Code: phiguard.ErrForbidden} },
		Run: func(context.Context, authz.Actor, map[string]string, int) (Rows, error) {
			ran = true
			return Rows{Columns: []string{"dx"}}, nil
		}}
	if err := reg.Add(rep); err != nil {
		t.Fatal(err)
	}
	svc, _ := newSvc(t, reg, nil)
	if _, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "clinical.codes", nil); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("got %v", err)
	}
	if ran {
		t.Error("Run ran after Access refused")
	}
}

func TestAuditFailureReturnsNothing(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(people([][]string{{"SYNTH Ada"}}, nil)); err != nil {
		t.Fatal(err)
	}
	svc, err := New(reg, fakePolicies{}, &fakeAuditor{err: errors.New("chain")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := svc.Run(context.Background(), actor(authz.RoleAdmin), "customers.people", nil)
	if codeOf(err) != phiguard.ErrInternal || rows.Values != nil {
		t.Errorf("run: %v %+v", err, rows)
	}
	b, err := svc.Export(context.Background(), actor(authz.RoleAdmin), "customers.people", nil)
	if codeOf(err) != phiguard.ErrInternal || b != nil {
		t.Errorf("export: %v %q", err, b)
	}
}

func TestExportRoles(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(people([][]string{{"SYNTH Ada"}}, nil)); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(metric("scheduling.count")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	svc, aud := newSvc(t, reg, fakeSettings{})
	// P1, default export roles: admin only.
	if _, err := svc.Export(ctx, actor(authz.RoleFrontDesk), "customers.people", nil); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("front desk P1: %v", err)
	}
	if e := aud.events[0]; e.Action != ActionExport || e.Outcome != OutcomeDenied {
		t.Errorf("event %+v", e)
	}
	if _, err := svc.Export(ctx, actor(authz.RoleAdmin), "customers.people", nil); err != nil {
		t.Errorf("admin P1: %v", err)
	}
	// P0: every role that runs it.
	if _, err := svc.Export(ctx, actor(authz.RoleFrontDesk), "scheduling.count", nil); err != nil {
		t.Errorf("front desk P0: %v", err)
	}
	// Widened by the setting.
	svc2, _ := newSvc(t, reg, fakeSettings{SettingExportRoles: "admin,front_desk"})
	if _, err := svc2.Export(ctx, actor(authz.RoleFrontDesk), "customers.people", nil); err != nil {
		t.Errorf("front desk widened: %v", err)
	}
	// List says the same.
	list, err := svc.List(ctx, actor(authz.RoleFrontDesk))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "customers.people" || list[0].Exportable || !list[1].Exportable {
		t.Errorf("list %+v", list)
	}
}

func TestExportCSV(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(people([][]string{{"=HYPERLINK(\"x\")"}, {"SYNTH, Ada"}, {"-5"}, {"@SUM(1)"}}, nil)); err != nil {
		t.Fatal(err)
	}
	svc, aud := newSvc(t, reg, nil)
	b, err := svc.Export(context.Background(), actor(authz.RoleAdmin), "customers.people", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "name\r\n\"'=HYPERLINK(\"\"x\"\")\"\r\n\"SYNTH, Ada\"\r\n-5\r\n'@SUM(1)\r\n"
	if string(b) != want {
		t.Errorf("csv %q", b)
	}
	if len(aud.events) != 1 || aud.events[0].Action != ActionExport || aud.events[0].Outcome != OutcomeAllowed {
		t.Errorf("events %+v", aud.events)
	}
}

func TestListAndDashboards(t *testing.T) {
	reg := NewRegistry()
	adminOnly := metric("payments.total")
	adminOnly.Roles = []authz.Role{authz.RoleAdmin}
	for _, r := range []Report{metric("scheduling.count"), adminOnly} {
		if err := reg.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.AddDashboard(Dashboard{ID: "scheduling.home", Module: "scheduling", Title: "SYNTH home", Reports: []string{"scheduling.count", "payments.total"}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.AddDashboard(Dashboard{ID: "payments.home", Module: "payments", Title: "SYNTH money", Reports: []string{"payments.total"}}); err != nil {
		t.Fatal(err)
	}
	svc, aud := newSvc(t, reg, nil)
	ds, err := svc.Dashboards(context.Background(), actor(authz.RoleFrontDesk))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].ID != "scheduling.home" || len(ds[0].Reports) != 1 || ds[0].Reports[0] != "scheduling.count" {
		t.Errorf("front desk dashboards %+v", ds)
	}
	ds, _ = svc.Dashboards(context.Background(), actor(authz.RoleAdmin))
	if len(ds) != 2 {
		t.Errorf("admin dashboards %+v", ds)
	}
	if list, _ := svc.List(context.Background(), actor(authz.RoleClinician)); len(list) != 0 {
		t.Errorf("clinician list %+v", list)
	}
	if len(aud.events) != 0 {
		t.Errorf("listing wrote %d events", len(aud.events))
	}
}

func TestSettingsDefs(t *testing.T) {
	for _, d := range Settings() {
		if d.Module() != "reporting" {
			t.Errorf("%s", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s default: %v", d.Key, err)
		}
		if d.Kind == "bool" {
			t.Errorf("%s is an on/off setting", d.Key)
		}
	}
	if r := parseRoles("anything"); len(r) != 1 || !r[authz.RoleAdmin] {
		t.Errorf("fallback %v", r)
	}
}
