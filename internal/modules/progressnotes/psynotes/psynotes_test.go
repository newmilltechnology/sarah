package psynotes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/switches"
)

const (
	synthTenant    = "5c5c5c5c-0000-4000-8000-000000000001"
	synthOther     = "5c5c5c5c-0000-4000-8000-000000000002"
	synthAuthor    = "5c5c5c5c-0000-4000-8000-0000000000c1"
	synthColleague = "5c5c5c5c-0000-4000-8000-0000000000c2"
	synthOffTeam   = "5c5c5c5c-0000-4000-8000-0000000000c3"
	synthAdmin     = "5c5c5c5c-0000-4000-8000-0000000000a1"
	synthDesk      = "5c5c5c5c-0000-4000-8000-0000000000f1"
	synthClient    = "5c5c5c5c-0000-4000-8000-0000000000d1"
	synthAppt      = "5c5c5c5c-0000-4000-8000-0000000000e1"
	synthText      = "SYNTH psychotherapy note text"
)

var synthDay = time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC)

// team puts the author and a colleague on the client's care team.
type team struct{}

func (team) OnCareTeam(tenantID, clinicianID, clientRef string) bool {
	return tenantID == synthTenant && clientRef == synthClient &&
		(clinicianID == synthAuthor || clinicianID == synthColleague)
}

type policies struct{ fail bool }

func (p policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	if p.fail {
		return authz.Policy{}, errors.New("SYNTH policy down")
	}
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type switchOn struct {
	on   bool
	fail bool
}

func (s switchOn) PsychotherapyNotesEnabled(ctx context.Context, tenantID string) (bool, error) {
	if s.fail {
		return false, errors.New("SYNTH settings down")
	}
	return s.on, nil
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

func newSvc(t *testing.T, enabled Enabled) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	store, log := NewMemoryStore(), audit.NewMemoryStore()
	svc, err := NewService(store, policies{}, enabled, audit.NewWriter(log), func() time.Time { return synthDay })
	if err != nil {
		t.Fatal(err)
	}
	return svc, store, log
}

func chain(t *testing.T, log *audit.MemoryStore) []audit.Event {
	t.Helper()
	all, err := log.All(context.Background(), synthTenant)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	return all
}

func noPHI(t *testing.T, events []audit.Event) {
	t.Helper()
	for _, e := range events {
		s := fmt.Sprintf("%+v", e)
		for _, bad := range []string{"SYNTH psychotherapy", synthAppt} {
			if strings.Contains(s, bad) {
				t.Errorf("audit event carries %q", bad)
			}
		}
	}
}

func TestCheck(t *testing.T) {
	good := Note{ID: synthAppt, TenantID: synthTenant, ClientID: synthClient, AuthorUserID: synthAuthor,
		Kind: KindNote, SessionDate: synthDay, Body: "  " + synthText + "  ", CreatedAt: synthDay.Add(123 * time.Nanosecond)}
	n, err := Check(good)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if n.Body != synthText || n.SessionDate.Hour() != 0 || n.CreatedAt.Nanosecond()%1000 != 0 {
		t.Errorf("normalised = %v %v %v", n.Body, n.SessionDate, n.CreatedAt)
	}
	bad := map[string]func(n *Note){
		"bad id":             func(n *Note) { n.ID = "x" },
		"bad tenant":         func(n *Note) { n.TenantID = "" },
		"bad appointment":    func(n *Note) { n.AppointmentID = "nope" },
		"bad kind":           func(n *Note) { n.Kind = "session" },
		"note amends":        func(n *Note) { n.AmendsNoteID = synthAppt },
		"addendum amends no": func(n *Note) { n.Kind = KindAddendum },
		"empty body":         func(n *Note) { n.Body = "   " },
		"long body":          func(n *Note) { n.Body = strings.Repeat("a", MaxBodyRunes+1) },
		"invalid utf8":       func(n *Note) { n.Body = "\xff" },
		"no session date":    func(n *Note) { n.SessionDate = time.Time{} },
		"no creation time":   func(n *Note) { n.CreatedAt = time.Time{} },
	}
	for name, mutate := range bad {
		n := good
		mutate(&n)
		if _, err := Check(n); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestEnvelope(t *testing.T) {
	kek := bytes.Repeat([]byte{7}, 32)
	n := Note{ID: synthAppt, TenantID: synthTenant, ClientID: synthClient, AuthorUserID: synthAuthor, Body: synthText}
	s, err := SealNote(kek, n)
	if err != nil {
		t.Fatalf("SealNote: %v", err)
	}
	if bytes.Contains(s.Body, []byte(synthText)) || bytes.Contains(s.DEK, []byte(synthText)) {
		t.Fatal("sealed note holds the text")
	}
	got, err := OpenNote(kek, n, s)
	if err != nil || got != synthText {
		t.Fatalf("OpenNote = %q, %v", got, err)
	}
	s2, _ := SealNote(kek, n)
	if bytes.Equal(s.Body, s2.Body) || bytes.Equal(s.DEK, s2.DEK) {
		t.Error("two seals of one note match")
	}
	other := bytes.Repeat([]byte{8}, 32)
	if _, err := OpenNote(other, n, s); !errors.Is(err, ErrSealed) {
		t.Errorf("other key: %v", err)
	}
	for name, mutate := range map[string]func(n *Note){
		"tenant": func(n *Note) { n.TenantID = synthOther },
		"client": func(n *Note) { n.ClientID = synthOther },
		"author": func(n *Note) { n.AuthorUserID = synthColleague },
		"note":   func(n *Note) { n.ID = synthOther },
	} {
		moved := n
		mutate(&moved)
		if _, err := OpenNote(kek, moved, s); !errors.Is(err, ErrSealed) {
			t.Errorf("%s changed: %v", name, err)
		}
	}
	n2 := n
	n2.ID = synthOther
	s3, _ := SealNote(kek, n2)
	if _, err := OpenNote(kek, n, Sealed{DEK: s3.DEK, Body: s.Body}); !errors.Is(err, ErrSealed) {
		t.Errorf("swapped data key: %v", err)
	}
	if _, err := OpenNote(kek, n, Sealed{DEK: s.DEK, Body: s3.Body}); !errors.Is(err, ErrSealed) {
		t.Errorf("swapped body: %v", err)
	}
	if _, err := SealNote(kek[:31], n); !errors.Is(err, ErrKEK) {
		t.Errorf("short key: %v", err)
	}
	if _, err := OpenNote(kek[:31], n, s); !errors.Is(err, ErrKEK) {
		t.Errorf("short key open: %v", err)
	}
}

func TestAuthorWritesAndReadsOwn(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newSvc(t, nil)
	author := actor(synthAuthor, authz.RoleClinician)
	n, err := svc.Write(ctx, author, synthClient, KindNote, "", synthAppt, synthDay, synthText)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n.AuthorUserID != synthAuthor || n.AppointmentID != synthAppt || !n.Synthetic {
		t.Fatalf("Write returned %#v", n)
	}
	add, err := svc.Write(ctx, author, synthClient, KindAddendum, n.ID, "", synthDay, "SYNTH psychotherapy addendum")
	if err != nil || add.AmendsNoteID != n.ID {
		t.Fatalf("addendum = %v, %v", add, err)
	}
	list, err := svc.List(ctx, author, synthClient)
	if err != nil || len(list) != 2 || list[0].Body != synthText {
		t.Fatalf("List = %d notes, %v", len(list), err)
	}
	events := chain(t, log)
	want := []string{AuditWrite + "/allowed", AuditWrite + "/allowed", AuditRead + "/allowed"}
	if len(events) != len(want) {
		t.Fatalf("%d events, want %d", len(events), len(want))
	}
	for i, e := range events {
		if e.Action+"/"+e.Outcome != want[i] {
			t.Errorf("event %d = %s/%s", i, e.Action, e.Outcome)
		}
	}
	if events[0].ObjectID != n.ID || events[2].ObjectID != synthClient {
		t.Errorf("objects = %s %s", events[0].ObjectID, events[2].ObjectID)
	}
	noPHI(t, events)
}

func TestColleagueSeesNothingAndCannotAmend(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newSvc(t, nil)
	n, err := svc.Write(ctx, actor(synthAuthor, authz.RoleClinician), synthClient, KindNote, "", "", synthDay, synthText)
	if err != nil {
		t.Fatal(err)
	}
	colleague := actor(synthColleague, authz.RoleClinician)
	list, err := svc.List(ctx, colleague, synthClient)
	if err != nil || len(list) != 0 {
		t.Fatalf("colleague List = %d notes, %v; want none of the author's", len(list), err)
	}
	if _, err := svc.Write(ctx, colleague, synthClient, KindAddendum, n.ID, "", synthDay, "SYNTH"); !errors.Is(err, ErrBadNote) {
		t.Fatalf("colleague addendum: err = %v, want ErrBadNote", err)
	}
	if own, err := svc.Write(ctx, colleague, synthClient, KindNote, "", "", synthDay, "SYNTH colleague note"); err != nil {
		t.Fatalf("colleague's own note: %v", err)
	} else if list, _ := svc.List(ctx, actor(synthAuthor, authz.RoleClinician), synthClient); len(list) != 1 || list[0].ID == own.ID {
		t.Fatal("the author sees the colleague's note")
	}
	events := chain(t, log)
	// The addendum passed the decision and was audited allowed; the store
	// then refused it (not the colleague's note) and that is audited too.
	last := events[3]
	if last.Action != AuditWrite || last.Outcome != OutcomeError {
		t.Errorf("refused addendum audited as %s/%s", last.Action, last.Outcome)
	}
	noPHI(t, events)
}

func TestRefusedActors(t *testing.T) {
	ctx := context.Background()
	cases := map[string]authz.Actor{
		"admin":          actor(synthAdmin, authz.RoleAdmin),
		"front desk":     actor(synthDesk, authz.RoleFrontDesk),
		"off the team":   actor(synthOffTeam, authz.RoleClinician),
		"no mfa":         {TenantID: synthTenant, UserID: synthAuthor, Role: authz.RoleClinician},
		"another clinic": {TenantID: synthOther, UserID: synthAuthor, Role: authz.RoleClinician, MFAVerified: true},
		"disabled user":  {TenantID: synthTenant, UserID: synthAuthor, Role: authz.RoleClinician, MFAVerified: true, Disabled: true},
	}
	for name, a := range cases {
		svc, store, log := newSvc(t, nil)
		if _, err := store.ListForAuthor(ctx, synthTenant, synthClient, synthAuthor); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Write(ctx, a, synthClient, KindNote, "", "", synthDay, synthText); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s Write: err = %v", name, err)
		}
		if _, err := svc.List(ctx, a, synthClient); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s List: err = %v", name, err)
		}
		if list, _ := store.ListForAuthor(ctx, synthTenant, synthClient, synthAuthor); len(list) != 0 {
			t.Errorf("%s: a note was saved", name)
		}
		if a.TenantID != synthTenant {
			continue
		}
		events := chain(t, log)
		if len(events) != 2 || events[0].Outcome != OutcomeDenied || events[1].Outcome != OutcomeDenied {
			t.Errorf("%s: events = %+v", name, events)
		}
	}
}

func TestDisabledClinic(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newSvc(t, switchOn{on: false})
	author := actor(synthAuthor, authz.RoleClinician)
	_, werr := svc.Write(ctx, author, synthClient, KindNote, "", "", synthDay, synthText)
	_, lerr := svc.List(ctx, author, synthClient)
	if !errors.Is(werr, ErrDisabled) || !errors.Is(lerr, ErrDisabled) {
		t.Fatalf("errors = %v, %v", werr, lerr)
	}
	if werr.Error() != ErrForbidden.Error() {
		t.Error("disabled is distinguishable from forbidden")
	}
	for _, e := range chain(t, log) {
		if e.Outcome != OutcomeDenied {
			t.Errorf("event %s/%s", e.Action, e.Outcome)
		}
	}
	on, _, _ := newSvc(t, switchOn{on: true})
	if _, err := on.Write(ctx, author, synthClient, KindNote, "", "", synthDay, synthText); err != nil {
		t.Errorf("enabled clinic: %v", err)
	}
	broken, _, _ := newSvc(t, switchOn{fail: true})
	if _, err := broken.Write(ctx, author, synthClient, KindNote, "", "", synthDay, synthText); !errors.Is(err, ErrInternal) {
		t.Errorf("settings down: %v", err)
	}
}

func TestBadNoteAndPolicyFailure(t *testing.T) {
	ctx := context.Background()
	svc, _, log := newSvc(t, nil)
	author := actor(synthAuthor, authz.RoleClinician)
	if _, err := svc.Write(ctx, author, synthClient, KindNote, "", "", synthDay, "   "); !errors.Is(err, ErrBadNote) {
		t.Errorf("empty: %v", err)
	}
	if _, err := svc.Write(ctx, author, synthClient, KindAddendum, synthOther, "", synthDay, "SYNTH"); !errors.Is(err, ErrBadNote) {
		t.Errorf("addendum to nothing: %v", err)
	}
	if events := chain(t, log); len(events) != 3 || events[0].Outcome != OutcomeDenied {
		t.Errorf("events = %+v", events)
	}
	store, alog := NewMemoryStore(), audit.NewMemoryStore()
	down, _ := NewService(store, policies{fail: true}, nil, audit.NewWriter(alog), nil)
	if _, err := down.Write(ctx, author, synthClient, KindNote, "", "", synthDay, synthText); !errors.Is(err, ErrInternal) {
		t.Errorf("policy down: %v", err)
	}
	if _, err := NewService(nil, policies{}, nil, audit.NewWriter(alog), nil); err == nil {
		t.Error("NewService accepted a nil store")
	}
}

func TestNoteNeverPrintsBody(t *testing.T) {
	n := Note{ID: synthAppt, TenantID: synthTenant, ClientID: synthClient, AuthorUserID: synthAuthor,
		Kind: KindNote, AppointmentID: synthAppt, SessionDate: synthDay, Body: synthText}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "note", n)
	js, _ := json.Marshal(n)
	for _, s := range []string{fmt.Sprintf("%v", n), fmt.Sprintf("%+v", n), fmt.Sprintf("%#v", n), buf.String(), string(js)} {
		if strings.Contains(s, "SYNTH psychotherapy") {
			t.Errorf("body printed: %s", s)
		}
	}
	if !ExcludedFromRecordExport {
		t.Error("psychotherapy notes must be excluded from record export")
	}
}
