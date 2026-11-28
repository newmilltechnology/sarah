package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
)

const (
	synthColleague = "4b4b4b4b-0000-4000-8000-0000000000c3"
	synthAppt      = "4b4b4b4b-0000-4000-8000-0000000000e1"
	draftText      = "SYNTH draft text"
)

// teamOfTwo puts the clinician and a colleague on the client's care team.
type teamOfTwo struct{}

func (teamOfTwo) OnCareTeam(tenantID, clinicianID, clientRef string) bool {
	return tenantID == synthTenant && clientRef == synthClient &&
		(clinicianID == synthClinician || clinicianID == synthColleague)
}

type twoPolicies struct{}

func (twoPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	p, _ := policies{}.Policy(ctx, tenantID)
	p.CareTeam = teamOfTwo{}
	return p, nil
}

type fixedRules struct {
	r    Rules
	fail bool
}

func (f fixedRules) NoteRules(ctx context.Context, tenantID string) (Rules, error) {
	if f.fail {
		return Rules{}, errors.New("SYNTH settings down")
	}
	return f.r, nil
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newDraftSvc(t *testing.T, rules RuleSource) (*Service, *MemoryStore, *audit.MemoryStore, *clock) {
	t.Helper()
	store, log := NewMemoryStore(), audit.NewMemoryStore()
	c := &clock{now: synthDay}
	svc, err := NewService(store, twoPolicies{}, audit.NewWriter(log), c.Now)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithCustomers(knownCustomers{})
	if rules != nil {
		svc = svc.WithRules(rules)
	}
	return svc, store, log, c
}

func outcomes(t *testing.T, log *audit.MemoryStore) []string {
	t.Helper()
	var out []string
	for _, e := range chain(t, log) {
		out = append(out, e.Action+"/"+e.Outcome)
		s := fmt.Sprintf("%+v", e)
		for _, bad := range []string{"SYNTH draft", "SYNTH s", synthAppt, FormatSOAP} {
			if strings.Contains(s, bad) {
				t.Errorf("audit event carries %q", bad)
			}
		}
	}
	return out
}

func soapBody(t *testing.T, s string) string {
	t.Helper()
	b, err := EncodeSections(FormatSOAP, map[string]string{"subjective": "SYNTH s " + s, "objective": "", "assessment": "", "plan": ""})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCheckDefaultsAndDrafts(t *testing.T) {
	base := Note{ID: synthAppt, TenantID: synthTenant, ClientID: synthClient, AuthorUserID: synthClinician,
		Kind: KindSession, SessionDate: synthDay, Body: draftText, CreatedAt: synthDay}
	n, err := Check(base)
	if err != nil || n.Status != StatusSigned || n.Format != FormatFree || !n.SignedAt.Equal(synthDay) {
		t.Fatalf("defaults = %+v, %v", n, err)
	}
	d := base
	d.Status = StatusDraft
	if n, err := Check(d); err != nil || !n.SignedAt.IsZero() {
		t.Fatalf("draft = %+v, %v", n, err)
	}
	d.SignedAt = synthDay
	if _, err := Check(d); !errors.Is(err, ErrInvalid) {
		t.Errorf("draft with signed time: %v", err)
	}
	for name, mutate := range map[string]func(n *Note){
		"bad status":       func(n *Note) { n.Status = "final" },
		"bad format":       func(n *Note) { n.Format = "progress" },
		"bad appointment":  func(n *Note) { n.AppointmentID = "x" },
		"soap plain body":  func(n *Note) { n.Format = FormatSOAP },
		"soap wrong shape": func(n *Note) { n.Format = FormatSOAP; n.Body = `{"data":"x","assessment":"","plan":""}` },
	} {
		x := base
		mutate(&x)
		if _, err := Check(x); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	x := base
	x.Format, x.Body, x.AppointmentID = FormatSOAP, soapBody(t, "ok"), synthAppt
	if _, err := Check(x); err != nil {
		t.Errorf("soap note: %v", err)
	}
}

func TestDraftLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, _, log, c := newDraftSvc(t, nil)
	clin := actor(synthClinician, authz.RoleClinician)
	d, err := svc.SaveDraft(ctx, clin, synthClient, KindSession, "", FormatSOAP, "", synthDay, soapBody(t, "one"))
	if err != nil || d.Status != StatusDraft || d.Format != FormatSOAP {
		t.Fatalf("SaveDraft = %+v, %v", d, err)
	}
	c.now = synthDay.Add(time.Hour)
	u, err := svc.UpdateDraft(ctx, clin, synthClient, d.ID, FormatDAP, synthAppt, synthDay, `{"data":"SYNTH draft d","assessment":"","plan":""}`)
	if err != nil || u.Format != FormatDAP || u.AppointmentID != synthAppt || !u.UpdatedAt.Equal(c.now) {
		t.Fatalf("UpdateDraft = %+v, %v", u, err)
	}
	c.now = synthDay.Add(2 * time.Hour)
	sgn, err := svc.Sign(ctx, clin, synthClient, d.ID)
	if err != nil || sgn.Status != StatusSigned || !sgn.SignedAt.Equal(c.now) {
		t.Fatalf("Sign = %+v, %v", sgn, err)
	}
	if _, err := svc.UpdateDraft(ctx, clin, synthClient, d.ID, FormatFree, "", synthDay, draftText); !errors.Is(err, ErrBadNote) {
		t.Errorf("update signed: %v", err)
	}
	if _, err := svc.Sign(ctx, clin, synthClient, d.ID); !errors.Is(err, ErrBadNote) {
		t.Errorf("sign twice: %v", err)
	}
	if err := svc.Discard(ctx, clin, synthClient, d.ID); !errors.Is(err, ErrBadNote) {
		t.Errorf("discard signed: %v", err)
	}
	list, err := svc.List(ctx, clin, synthClient)
	if err != nil || len(list) != 1 || list[0].Status != StatusSigned || list[0].Format != FormatDAP {
		t.Fatalf("List = %+v, %v", list, err)
	}
	gone, _ := svc.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText)
	if err := svc.Discard(ctx, clin, synthClient, gone.ID); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if list, _ := svc.List(ctx, clin, synthClient); len(list) != 1 {
		t.Errorf("discarded draft still listed: %d notes", len(list))
	}
	want := []string{
		AuditDraft + "/allowed", AuditUpdate + "/allowed", AuditSign + "/allowed",
		AuditUpdate + "/denied", AuditSign + "/denied", AuditDiscard + "/denied",
		AuditRead + "/allowed", AuditDraft + "/allowed", AuditDiscard + "/allowed", AuditRead + "/allowed",
	}
	got := outcomes(t, log)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("audit =\n%v\nwant\n%v", got, want)
	}
}

func TestDraftsBelongToTheirAuthor(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newDraftSvc(t, nil)
	clin, colleague, admin := actor(synthClinician, authz.RoleClinician), actor(synthColleague, authz.RoleClinician), actor(synthAdmin, authz.RoleAdmin)
	d, err := svc.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []authz.Actor{colleague, admin} {
		if list, err := svc.List(ctx, a, synthClient); err != nil || len(list) != 0 {
			t.Errorf("%s sees %d notes, %v", a.Role, len(list), err)
		}
	}
	if _, err := svc.UpdateDraft(ctx, colleague, synthClient, d.ID, "", "", synthDay, "SYNTH"); !errors.Is(err, ErrForbidden) {
		t.Errorf("colleague update: %v", err)
	}
	if _, err := svc.Sign(ctx, colleague, synthClient, d.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("colleague sign: %v", err)
	}
	if err := svc.Discard(ctx, colleague, synthClient, d.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("colleague discard: %v", err)
	}
	if _, err := svc.Sign(ctx, admin, synthClient, d.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("admin sign: %v", err)
	}
	if _, err := svc.Sign(ctx, clin, synthClient, d.ID); err != nil {
		t.Fatal(err)
	}
	for _, a := range []authz.Actor{colleague, admin} {
		if list, err := svc.List(ctx, a, synthClient); err != nil || len(list) != 1 {
			t.Errorf("%s after signing sees %d notes, %v", a.Role, len(list), err)
		}
	}
	desk := actor(synthDesk, authz.RoleFrontDesk)
	if _, err := svc.SaveDraft(ctx, desk, synthClient, KindSession, "", "", "", synthDay, draftText); !errors.Is(err, ErrForbidden) {
		t.Errorf("front desk draft: %v", err)
	}
	if _, err := svc.SaveDraft(ctx, admin, synthClient, KindSession, "", "", "", synthDay, draftText); !errors.Is(err, ErrForbidden) {
		t.Errorf("admin draft: %v", err)
	}
	if _, err := svc.List(ctx, desk, synthClient); !errors.Is(err, ErrForbidden) {
		t.Errorf("front desk list: %v", err)
	}
}

func TestAddendaNameSignedNotesOnly(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newDraftSvc(t, nil)
	clin := actor(synthClinician, authz.RoleClinician)
	d, _ := svc.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText)
	if _, err := svc.SaveDraft(ctx, clin, synthClient, KindAddendum, d.ID, "", "", synthDay, "SYNTH add"); !errors.Is(err, ErrBadNote) {
		t.Errorf("draft addendum to a draft: %v", err)
	}
	if _, err := svc.Write(ctx, clin, synthClient, KindAddendum, d.ID, synthDay, "SYNTH add"); !errors.Is(err, ErrBadNote) {
		t.Errorf("addendum to a draft: %v", err)
	}
	if _, err := svc.Sign(ctx, clin, synthClient, d.ID); err != nil {
		t.Fatal(err)
	}
	add, err := svc.SaveDraft(ctx, clin, synthClient, KindAddendum, d.ID, "", "", synthDay, "SYNTH add")
	if err != nil {
		t.Fatalf("addendum draft to a signed note: %v", err)
	}
	if _, err := svc.Sign(ctx, clin, synthClient, add.ID); err != nil {
		t.Errorf("sign addendum: %v", err)
	}
}

func TestRules(t *testing.T) {
	ctx := context.Background()
	clin := actor(synthClinician, authz.RoleClinician)
	soapOnly, _, _, _ := newDraftSvc(t, fixedRules{r: Rules{Formats: []string{FormatSOAP}, RequireAppointment: true}})
	if _, err := soapOnly.SaveDraft(ctx, clin, synthClient, KindSession, "", FormatFree, "", synthDay, draftText); !errors.Is(err, ErrBadNote) {
		t.Errorf("disallowed format: %v", err)
	}
	if _, err := soapOnly.Write(ctx, clin, synthClient, KindSession, "", synthDay, draftText); !errors.Is(err, ErrBadNote) {
		t.Errorf("Write with free text off: %v", err)
	}
	d, err := soapOnly.SaveDraft(ctx, clin, synthClient, KindSession, "", FormatSOAP, "", synthDay, soapBody(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := soapOnly.Sign(ctx, clin, synthClient, d.ID); !errors.Is(err, ErrBadNote) {
		t.Errorf("sign without appointment: %v", err)
	}
	if _, err := soapOnly.UpdateDraft(ctx, clin, synthClient, d.ID, FormatSOAP, synthAppt, synthDay, soapBody(t, "x")); err != nil {
		t.Fatal(err)
	}
	if _, err := soapOnly.Sign(ctx, clin, synthClient, d.ID); err != nil {
		t.Errorf("sign with appointment: %v", err)
	}
	noDiscard, _, _, _ := newDraftSvc(t, fixedRules{r: Rules{}})
	d2, _ := noDiscard.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText)
	if err := noDiscard.Discard(ctx, clin, synthClient, d2.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("discard off: %v", err)
	}
	broken, _, _, _ := newDraftSvc(t, fixedRules{fail: true})
	if _, err := broken.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText); !errors.Is(err, ErrInternal) {
		t.Errorf("rules down: %v", err)
	}
	if _, err := broken.Write(ctx, clin, synthClient, KindSession, "", synthDay, draftText); !errors.Is(err, ErrInternal) {
		t.Errorf("Write with rules down: %v", err)
	}
}

// signedOnly is a Store with no drafts, like a store written before them.
type signedOnly struct{ *MemoryStore }

func (s signedOnly) Insert(ctx context.Context, n Note) error { return s.MemoryStore.Insert(ctx, n) }
func (s signedOnly) ListForClient(ctx context.Context, tenantID, clientID string) ([]Note, error) {
	return s.MemoryStore.ListForClient(ctx, tenantID, clientID)
}

func TestDraftsNeedADraftStore(t *testing.T) {
	ctx := context.Background()
	var st Store = struct{ Store }{signedOnly{NewMemoryStore()}}
	svc, _ := NewService(st, twoPolicies{}, audit.NewWriter(audit.NewMemoryStore()), func() time.Time { return synthDay })
	svc.WithCustomers(knownCustomers{})
	clin := actor(synthClinician, authz.RoleClinician)
	if _, err := svc.SaveDraft(ctx, clin, synthClient, KindSession, "", "", "", synthDay, draftText); !errors.Is(err, ErrInternal) {
		t.Errorf("SaveDraft without a DraftStore: %v", err)
	}
	if _, err := svc.Write(ctx, clin, synthClient, KindSession, "", synthDay, draftText); err != nil {
		t.Errorf("Write without a DraftStore: %v", err)
	}
}

func TestOverdue(t *testing.T) {
	day := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	list := []Note{
		{ID: "a", Status: StatusDraft, SessionDate: day},
		{ID: "b", Status: StatusDraft, SessionDate: day.AddDate(0, 0, 2)},
		{ID: "c", Status: StatusSigned, SessionDate: day.AddDate(0, 0, -5)},
		{ID: "d", Status: StatusDraft, SessionDate: day.AddDate(0, 0, -1)},
	}
	now := day.Add(72 * time.Hour)
	got := Overdue(list, now, 72)
	if len(got) != 1 || got[0].ID != "d" {
		t.Errorf("at the boundary: %v", got)
	}
	got = Overdue(list, now.Add(time.Second), 72)
	if len(got) != 2 || got[0].ID != "d" || got[1].ID != "a" {
		t.Errorf("a second later: %v", got)
	}
}
