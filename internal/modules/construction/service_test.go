package construction

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

type fixture struct {
	svc                  *Service
	store                *MemoryStore
	chain                *audit.MemoryStore
	now                  time.Time
	tenant               string
	office, crewA, crewB authz.Actor
	vendor, other        authz.Actor
	kicks                int
}

func uid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func key() []byte { return bytes.Repeat([]byte{7}, 32) }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), chain: audit.NewMemoryStore(),
		now: time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC), tenant: uid(t)}
	mk := func(r authz.Role) authz.Actor {
		return authz.Actor{TenantID: f.tenant, UserID: uid(t), Role: r, MFAVerified: true}
	}
	f.office, f.crewA, f.crewB, f.vendor = mk(authz.RoleAdmin), mk(authz.RoleFrontDesk), mk(authz.RoleMaintenanceTech), mk(authz.RoleVendor)
	f.other = authz.Actor{TenantID: uid(t), UserID: uid(t), Role: authz.RoleAdmin}
	svc, err := New(Deps{Store: f.store, Writer: audit.NewWriter(f.chain), FieldKey: key(), Crew: DefaultCrew,
		Location: func(context.Context, string) (*time.Location, error) { return time.UTC, nil },
		Now:      func() time.Time { return f.now }, Kick: func(string) { f.kicks++ }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func codeOf(err error) phiguard.Code { return phiguard.ClientOf(err).Code }

func (f *fixture) lastAction(t *testing.T) string {
	t.Helper()
	e, ok, err := f.chain.Last(context.Background(), f.tenant)
	if err != nil || !ok {
		t.Fatal("no audit event")
	}
	return e.Action + "/" + e.Outcome
}

func (f *fixture) site(t *testing.T, name string) Site {
	t.Helper()
	s, err := f.svc.CreateSite(context.Background(), f.office, SiteInput{Name: name,
		Info: SiteInfo{Address: "SYNTH 1 Test Road", Hospital: "SYNTH General"}})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	return s
}

func savedLog(site string) LogInput {
	return LogInput{SiteID: site, Date: "2026-11-30", Status: LogSaved, Weather: []string{"Snow", "Windy", "Snow"},
		Text: LogText{Work: "SYNTH framed the north wall", Tomorrow: "SYNTH sheathing", CrewNote: "SYNTH bring gloves",
			Tools: []string{"SYNTH circular saw, guard sticks"}}}
}

func TestNewNeedsDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("New accepted empty deps")
	}
	f := newFixture(t)
	d := f.svc.d
	d.FieldKey = []byte("short")
	if _, err := New(d); err == nil {
		t.Fatal("New accepted a short key")
	}
}

func TestSites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Lakeside cabin")
	if s.Status != SiteActive || s.Info.Hospital != "SYNTH General" {
		t.Fatalf("site %+v", s)
	}
	// The info is sealed in the store.
	row, _ := f.store.GetSite(ctx, f.tenant, s.ID)
	if bytes.Contains(row.Sealed, []byte("SYNTH")) {
		t.Fatal("site info stored in the clear")
	}
	if _, err := f.svc.CreateSite(ctx, f.office, SiteInput{Name: "synth lakeside CABIN"}); codeOf(err) != CodeConflict {
		t.Fatalf("duplicate name: %v", err)
	}
	// Crew may add a site by name, not its info.
	if _, err := f.svc.CreateSite(ctx, f.crewA, SiteInput{Name: "SYNTH Hilltop"}); err != nil {
		t.Fatalf("crew add: %v", err)
	}
	if _, err := f.svc.CreateSite(ctx, f.crewA, SiteInput{Name: "SYNTH Ridge", Info: SiteInfo{GPS: "1, 2"}}); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew info: %v", err)
	}
	if _, err := f.svc.CreateSite(ctx, f.vendor, SiteInput{Name: "SYNTH V"}); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("vendor add: %v", err)
	}
	if got := f.lastAction(t); got != ObjectSite+ActRefused+"/"+OutcomeDenied {
		t.Fatalf("refusal audit %s", got)
	}
	list, err := f.svc.Sites(ctx, f.crewB)
	if err != nil || len(list) != 2 || list[0].Name != "SYNTH Hilltop" {
		t.Fatalf("sites %v %+v", err, list)
	}
	// Office edits and closes; crew may not.
	if _, err := f.svc.UpdateSite(ctx, f.crewA, s.ID, SiteInput{Name: "x", Status: SiteActive}); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew update: %v", err)
	}
	up, err := f.svc.UpdateSite(ctx, f.office, s.ID, SiteInput{Name: "SYNTH Lakeside", Status: SiteClosed, Info: SiteInfo{Cell: "SYNTH dock only"}})
	if err != nil || up.Status != SiteClosed || up.Info.Cell != "SYNTH dock only" || up.Info.Hospital != "" {
		t.Fatalf("update %v %+v", err, up)
	}
	// Other tenants see nothing.
	if _, err := f.svc.Site(ctx, f.other, s.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("other tenant: %v", err)
	}
	// Leads.
	if _, err := f.svc.SetLeads(ctx, f.office, s.ID, []Lead{{UserID: f.crewA.UserID, Position: "boss"}}); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("bad position: %v", err)
	}
	got, err := f.svc.SetLeads(ctx, f.office, s.ID, []Lead{{f.crewA.UserID, PositionSafetyRep}, {f.crewA.UserID, PositionSafetyRep}})
	if err != nil || len(got.Leads) != 1 {
		t.Fatalf("leads %v %+v", err, got.Leads)
	}
}

func TestLogVisibilityAndEdits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	l, err := f.svc.CreateLog(ctx, f.crewA, savedLog(s.ID))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(l.Weather) != 2 || l.Version != 1 || l.AuthorID != f.crewA.UserID {
		t.Fatalf("log %+v", l)
	}
	row, _ := f.store.GetLog(ctx, f.tenant, l.ID)
	if bytes.Contains(row.Sealed, []byte("SYNTH")) {
		t.Fatal("log text stored in the clear")
	}
	if _, err := f.svc.CreateLog(ctx, f.crewA, savedLog(s.ID)); codeOf(err) != CodeConflict {
		t.Fatalf("second log same day: %v", err)
	}
	// Another crew member cannot see it; the office can.
	if _, err := f.svc.Log(ctx, f.crewB, l.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("crew B read: %v", err)
	}
	if _, err := f.svc.Log(ctx, f.office, l.ID); err != nil {
		t.Fatalf("office read: %v", err)
	}
	if got := f.lastAction(t); got != ObjectLog+ActView+"/"+OutcomeAllowed {
		t.Fatalf("view audit %s", got)
	}
	// Only the author edits; a stale version conflicts; the old text is kept.
	in := savedLog(s.ID)
	in.Text.Work = "SYNTH framed and sheathed"
	if _, err := f.svc.UpdateLog(ctx, f.office, l.ID, 1, in); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("office edit: %v", err)
	}
	if _, err := f.svc.UpdateLog(ctx, f.crewA, l.ID, 7, in); codeOf(err) != CodeConflict {
		t.Fatalf("stale: %v", err)
	}
	in.Status = LogDraft
	if _, err := f.svc.UpdateLog(ctx, f.crewA, l.ID, 1, in); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("saved back to draft: %v", err)
	}
	in.Status = LogSaved
	up, err := f.svc.UpdateLog(ctx, f.crewA, l.ID, 1, in)
	if err != nil || up.Version != 2 || up.Text.Work != "SYNTH framed and sheathed" {
		t.Fatalf("edit %v %+v", err, up)
	}
	revs, err := f.svc.Revisions(ctx, f.office, l.ID)
	if err != nil || len(revs) != 1 || revs[0].Text.Work != "SYNTH framed the north wall" || revs[0].Version != 1 {
		t.Fatalf("revisions %v %+v", err, revs)
	}
	// Lists: crew sees own only.
	if _, err := f.svc.CreateLog(ctx, f.crewB, savedLog(s.ID)); err != nil {
		t.Fatal(err)
	}
	mine, err := f.svc.Logs(ctx, f.crewA, LogFilter{AuthorID: f.crewB.UserID})
	if err != nil || len(mine) != 1 || mine[0].AuthorID != f.crewA.UserID {
		t.Fatalf("crew list %v %+v", err, mine)
	}
	all, err := f.svc.Logs(ctx, f.office, LogFilter{SiteID: s.ID})
	if err != nil || len(all) != 2 {
		t.Fatalf("office list %v %d", err, len(all))
	}
}

func TestDraftsAreTheAuthors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	in := savedLog(s.ID)
	in.Status, in.Text.Work = LogDraft, ""
	d, err := f.svc.CreateLog(ctx, f.crewA, in)
	if err != nil {
		t.Fatalf("draft without work: %v", err)
	}
	if _, err := f.svc.Log(ctx, f.office, d.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("office read draft: %v", err)
	}
	list, _ := f.svc.Logs(ctx, f.office, LogFilter{})
	if len(list) != 0 {
		t.Fatalf("office lists a draft")
	}
	// Saving needs the work done; a draft's edit keeps no revision.
	in.Status = LogSaved
	if _, err := f.svc.UpdateLog(ctx, f.crewA, d.ID, 1, in); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("saved without work: %v", err)
	}
	in.Text.Work = "SYNTH poured footings"
	if _, err := f.svc.UpdateLog(ctx, f.crewA, d.ID, 1, in); err != nil {
		t.Fatal(err)
	}
	if revs, _ := f.svc.Revisions(ctx, f.crewA, d.ID); len(revs) != 0 {
		t.Fatalf("draft edit kept a revision")
	}
}

func TestLogInputChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	cases := map[string]func(*LogInput){
		"bad weather":  func(in *LogInput) { in.Weather = []string{"Hail"} },
		"future":       func(in *LogInput) { in.Date = "2026-12-02" },
		"bad date":     func(in *LogInput) { in.Date = "2026-11-31" },
		"no site":      func(in *LogInput) { in.SiteID = uid(t) },
		"bad status":   func(in *LogInput) { in.Status = "done" },
		"empty tool":   func(in *LogInput) { in.Text.Tools = []string{" "} },
		"long tomorow": func(in *LogInput) { in.Text.Tomorrow = string(bytes.Repeat([]byte("a"), MaxLong+1)) },
	}
	for name, mod := range cases {
		in := savedLog(s.ID)
		mod(&in)
		if _, err := f.svc.CreateLog(ctx, f.crewA, in); codeOf(err) != phiguard.ErrInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	in := savedLog(s.ID)
	in.Date = "2026-12-01" // tomorrow is allowed
	if _, err := f.svc.CreateLog(ctx, f.crewA, in); err != nil {
		t.Fatalf("tomorrow: %v", err)
	}
	if _, err := f.svc.UpdateSite(ctx, f.office, s.ID, SiteInput{Name: s.Name, Status: SiteClosed}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateLog(ctx, f.crewB, savedLog(s.ID)); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("closed site: %v", err)
	}
}

func TestChecksHazardsAndBoard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	s2 := f.site(t, "SYNTH Other")
	c, err := f.svc.FileCheck(ctx, f.crewA, CheckInput{SiteID: s.ID, Date: "2026-11-30", TalkHeld: true, TalkTopic: "SYNTH ice",
		Incident: IncidentCloseCall, IncidentNote: "SYNTH slip, no injury",
		Hazards: []HazardInput{{Kind: "Ice or slippery ground", Severity: SeverityHigh, Action: "SYNTH salted"}, {Kind: "SYNTH loose dog", Severity: SeverityLow}}})
	if err != nil {
		t.Fatalf("file: %v", err)
	}
	if !c.ReportNeeded || len(c.Hazards) != 2 || c.Hazards[0].Custom || !c.Hazards[1].Custom || c.Hazards[0].Action != "SYNTH salted" {
		t.Fatalf("check %+v", c)
	}
	bad := []CheckInput{
		{SiteID: s.ID, Date: "2026-11-30", Incident: "fire"},
		{SiteID: s.ID, Date: "2026-11-30", Incident: IncidentNone, TalkTopic: "no talk held"},
		{SiteID: s.ID, Date: "2026-11-30", Incident: IncidentNone, Hazards: []HazardInput{{Kind: "x", Severity: "extreme"}}},
	}
	for i, in := range bad {
		if _, err := f.svc.FileCheck(ctx, f.crewA, in); codeOf(err) != phiguard.ErrInvalid {
			t.Errorf("bad %d: %v", i, err)
		}
	}
	got, err := f.svc.Check(ctx, f.crewB, c.ID)
	if err != nil || len(got.Hazards) != 2 || got.Text.TalkTopic != "SYNTH ice" {
		t.Fatalf("read check %v %+v", err, got)
	}
	// The board: tomorrow and crew note from the latest day's logs only.
	old := savedLog(s.ID)
	old.Date, old.Text.Tomorrow = "2026-11-28", "SYNTH old plan"
	if _, err := f.svc.CreateLog(ctx, f.crewB, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateLog(ctx, f.crewA, savedLog(s.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostNote(ctx, f.crewB, "", "SYNTH safety meeting Friday"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostNote(ctx, f.crewB, s2.ID, "SYNTH other site only"); err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Board(ctx, f.crewB, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Logs) != 1 || b.Logs[0].Tomorrow != "SYNTH sheathing" || len(b.Hazards) != 2 || len(b.Notes) != 1 {
		t.Fatalf("board %+v", b)
	}
	// Clearing: crew B is neither reporter nor lead; then made safety rep.
	h := c.Hazards[0].ID
	if _, err := f.svc.ClearHazard(ctx, f.crewB, h); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew clear: %v", err)
	}
	if _, err := f.svc.SetLeads(ctx, f.office, s.ID, []Lead{{f.crewB.UserID, PositionSafetyRep}}); err != nil {
		t.Fatal(err)
	}
	cl, err := f.svc.ClearHazard(ctx, f.crewB, h)
	if err != nil || cl.Status != HazardCleared || cl.ClearedBy != f.crewB.UserID {
		t.Fatalf("clear %v %+v", err, cl)
	}
	if _, err := f.svc.ClearHazard(ctx, f.crewA, h); codeOf(err) != CodeConflict {
		t.Fatalf("clear twice: %v", err)
	}
	// Notes: only the office removes.
	all, _ := f.svc.Board(ctx, f.office, "")
	if len(all.Hazards) != 1 || len(all.Notes) != 2 {
		t.Fatalf("all-site board %+v", all)
	}
	n := all.Notes[0].ID
	if err := f.svc.RemoveNote(ctx, f.crewA, n); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew remove: %v", err)
	}
	if err := f.svc.RemoveNote(ctx, f.office, n); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveNote(ctx, f.office, n); codeOf(err) != CodeConflict {
		t.Fatalf("remove twice: %v", err)
	}
	if f.kicks == 0 {
		t.Fatal("writes never kicked the relay")
	}
}

func TestVendorAndStrangerRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	for _, a := range []authz.Actor{f.vendor, {TenantID: f.tenant, UserID: uid(t), Role: authz.RoleAdmin, Disabled: true}} {
		if _, err := f.svc.Board(ctx, a, s.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("board: %v", err)
		}
		if _, err := f.svc.FileCheck(ctx, a, CheckInput{SiteID: s.ID, Date: "2026-11-30", Incident: IncidentNone}); !errors.Is(err, ErrForbidden) {
			t.Errorf("check: %v", err)
		}
		if _, err := f.svc.Logs(ctx, a, LogFilter{}); !errors.Is(err, ErrForbidden) {
			t.Errorf("logs: %v", err)
		}
	}
}

func TestOwnerHooks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Site")
	l, _ := f.svc.CreateLog(ctx, f.crewA, savedLog(s.ID))
	if f.svc.LogExists(ctx, f.tenant, l.ID) != nil || f.svc.LogExists(ctx, f.other.TenantID, l.ID) == nil {
		t.Fatal("log exists")
	}
	if f.svc.MayWriteLog(ctx, f.crewA, l.ID) != nil || f.svc.MayWriteLog(ctx, f.office, l.ID) == nil {
		t.Fatal("log write rule")
	}
	if f.svc.MayReadLog(ctx, f.office, l.ID) != nil || f.svc.MayReadLog(ctx, f.crewB, l.ID) == nil {
		t.Fatal("log read rule")
	}
	if f.svc.MayReadSite(ctx, f.crewB, s.ID) != nil || f.svc.MayReadSite(ctx, f.vendor, s.ID) == nil {
		t.Fatal("site read rule")
	}
}

func TestTapLists(t *testing.T) {
	l := TapLists()
	l.Weather[0] = "changed"
	if Weather[0] != "Sunny" || len(TapLists().Hazards) != 14 {
		t.Fatal("tap lists")
	}
}

// Office staff do the office's work only where the build says so.
func TestOfficeRoles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.site(t, "SYNTH Office test")
	if _, err := f.svc.SetLeads(ctx, f.crewA, s.ID, nil); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk without Office: %v", err)
	}
	f.svc.d.Office = func(r authz.Role) bool { return r == authz.RoleFrontDesk }
	if _, err := f.svc.SetLeads(ctx, f.crewA, s.ID, []Lead{{f.crewB.UserID, PositionSupervisor}}); err != nil {
		t.Fatalf("front desk with Office: %v", err)
	}
	if _, err := f.svc.SetLeads(ctx, f.crewB, s.ID, nil); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew: %v", err)
	}
}
