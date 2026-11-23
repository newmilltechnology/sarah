package portal_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

func TestTokens(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		tok, hash, err := portal.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(tok) != 43 || strings.ContainsAny(tok, "+/=") || len(hash) != 32 {
			t.Fatalf("token shape: %d %d", len(tok), len(hash))
		}
		if seen[tok] {
			t.Fatal("repeated token")
		}
		seen[tok] = true
		h2, ok := portal.HashToken(tok)
		if !ok || !bytes.Equal(h2, hash) {
			t.Fatal("HashToken disagrees")
		}
	}
	tok, _, _ := portal.NewToken()
	for _, bad := range []string{"", "abc", tok + "A", tok[:42] + "!", strings.Repeat("=", 43)} {
		if _, ok := portal.HashToken(bad); ok {
			t.Fatalf("bad token accepted (len %d)", len(bad))
		}
	}
	tenant := portalfixtures.NewID()
	ref := portal.LinkRef(tenant, tok)
	gt, gk, ok := portal.ParseLinkRef(ref)
	if !ok || gt != tenant || gk != tok {
		t.Fatal("LinkRef round trip")
	}
	for _, bad := range []string{"", tok, "x." + tok, tenant + ".", tenant + ".abc"} {
		if _, _, ok := portal.ParseLinkRef(bad); ok {
			t.Fatal("bad ref accepted")
		}
	}
}

func TestCheckLink(t *testing.T) {
	now := time.Now()
	l, _ := portalfixtures.Link(portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID(), now, time.Hour)
	if _, err := portal.CheckLink(l); err != nil {
		t.Fatal(err)
	}
	mut := []func(*portal.Link){
		func(l *portal.Link) { l.ID = "x" },
		func(l *portal.Link) { l.SubjectID = "" },
		func(l *portal.Link) { l.Purpose = "other" },
		func(l *portal.Link) { l.TokenHash = l.TokenHash[:31] },
		func(l *portal.Link) { l.UsedAt = &now },
		func(l *portal.Link) { l.FailedChecks = 1 },
		func(l *portal.Link) { l.ExpiresAt = l.CreatedAt },
		func(l *portal.Link) { l.ExpiresAt = l.CreatedAt.Add(portal.MaxLinkLifetime + time.Second) },
		func(l *portal.Link) { l.CreatedAt = time.Time{} },
	}
	for i, m := range mut {
		c := l
		m(&c)
		if _, err := portal.CheckLink(c); !errors.Is(err, portal.ErrInvalid) {
			t.Errorf("mutation %d accepted", i)
		}
	}
}

func TestCheckFormAndValidate(t *testing.T) {
	f := portalfixtures.SampleForm(portalfixtures.NewID(), time.Now())
	clean, err := portal.CheckForm(f)
	if err != nil {
		t.Fatal(err)
	}
	if fd, _ := clean.Field("reason_for_visit"); fd.Class != phiguard.P2 {
		t.Fatal("zero class did not become P2")
	}
	bads := []func(*portal.Form){
		func(f *portal.Form) { f.Name = " " },
		func(f *portal.Form) { f.Version = 0 },
		func(f *portal.Form) { f.Fields = nil },
		func(f *portal.Form) { f.Fields[0].Key = "Bad Key" },
		func(f *portal.Form) { f.Fields[1].Key = f.Fields[0].Key },
		func(f *portal.Form) { f.Fields[0].Kind = "file" },
		func(f *portal.Form) { f.Fields[0].Options = []string{"x"} },
		func(f *portal.Form) { f.Fields[4].Options = nil },
		func(f *portal.Form) { f.Fields[4].Options = []string{"a", "a"} },
		func(f *portal.Form) { f.Fields[0].Label = "bad\x00label" },
		func(f *portal.Form) { f.Fields[0].Class = phiguard.Class(9) },
	}
	for i, m := range bads {
		c := portalfixtures.SampleForm(f.TenantID, time.Now())
		m(&c)
		if _, err := portal.CheckForm(c); !errors.Is(err, portal.ErrInvalid) {
			t.Errorf("bad form %d accepted", i)
		}
	}

	if out, err := clean.Validate(portalfixtures.SampleAnswers()); err != nil || len(out) != 5 {
		t.Fatalf("good answers: %v", err)
	}
	min := portal.Answers{"reason_for_visit": "  SYNTH x  ", "prior_therapy": portal.No, "last_seen": ""}
	out, err := clean.Validate(min)
	if err != nil || out["reason_for_visit"] != "SYNTH x" || len(out) != 2 {
		t.Fatalf("trim/drop: %v %v", err, out)
	}
	cases := map[string]struct {
		a       portal.Answers
		key     string
		problem string
	}{
		"unknown":  {portal.Answers{"reason_for_visit": "x", "prior_therapy": "yes", "nope": "x"}, "nope", portal.ProblemUnknownKey},
		"badkey":   {portal.Answers{"reason_for_visit": "x", "prior_therapy": "yes", "<script>": "x"}, "?", portal.ProblemUnknownKey},
		"required": {portal.Answers{"prior_therapy": "yes"}, "reason_for_visit", portal.ProblemRequired},
		"yesno":    {portal.Answers{"reason_for_visit": "x", "prior_therapy": "maybe"}, "prior_therapy", portal.ProblemBadYesNo},
		"date":     {portal.Answers{"reason_for_visit": "x", "prior_therapy": "no", "last_seen": "2024-02-30"}, "last_seen", portal.ProblemBadDate},
		"choice":   {portal.Answers{"reason_for_visit": "x", "prior_therapy": "no", "contact_time": "Night"}, "contact_time", portal.ProblemBadChoice},
		"control":  {portal.Answers{"reason_for_visit": "x", "prior_therapy": "no", "preferred_name": "a\nb"}, "preferred_name", portal.ProblemBadText},
		"long":     {portal.Answers{"reason_for_visit": "x", "prior_therapy": "no", "preferred_name": strings.Repeat("a", portal.MaxTextRunes+1)}, "preferred_name", portal.ProblemTooLong},
		"utf8":     {portal.Answers{"reason_for_visit": "\xff", "prior_therapy": "no"}, "reason_for_visit", portal.ProblemBadText},
	}
	for name, c := range cases {
		_, err := clean.Validate(c.a)
		var ae *portal.AnswerError
		if !errors.As(err, &ae) || ae.Key != c.key || ae.Problem != c.problem || !errors.Is(err, portal.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBookingRequestChecks(t *testing.T) {
	now := time.Now()
	b := portalfixtures.BookingRequest(portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID(), now.Add(time.Hour), now)
	if _, err := portal.CheckBookingRequest(b); err != nil {
		t.Fatal(err)
	}
	for i, m := range []func(*portal.BookingRequest){
		func(b *portal.BookingRequest) { b.Status = portal.StatusConfirmed },
		func(b *portal.BookingRequest) { b.End = b.Start },
		func(b *portal.BookingRequest) { b.End = b.Start.Add(9 * time.Hour) },
		func(b *portal.BookingRequest) { b.RequesterContact = "" },
		func(b *portal.BookingRequest) { b.RequesterName = strings.Repeat("a", portal.MaxRequesterNameRunes+1) },
		func(b *portal.BookingRequest) { b.StaffID = "x" },
	} {
		c := b
		m(&c)
		if _, err := portal.CheckBookingRequest(c); !errors.Is(err, portal.ErrInvalid) {
			t.Errorf("bad request %d accepted", i)
		}
	}
	if !portal.CanDecide(portal.StatusPending, portal.StatusConfirmed) || !portal.CanDecide(portal.StatusPending, portal.StatusDeclined) {
		t.Fatal("pending cannot be decided")
	}
	for _, p := range [][2]string{{portal.StatusConfirmed, portal.StatusDeclined}, {portal.StatusDeclined, portal.StatusConfirmed}, {portal.StatusPending, portal.StatusPending}} {
		if portal.CanDecide(p[0], p[1]) {
			t.Fatalf("%s to %s allowed", p[0], p[1])
		}
	}
}

func TestSealing(t *testing.T) {
	key := fieldKey(t)
	s := portal.Submission{ID: portalfixtures.NewID(), TenantID: portalfixtures.NewID(), ClientID: portalfixtures.NewID(),
		Answers: portalfixtures.SampleAnswers()}
	sealed, err := portal.SealAnswers(key, s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("SYNTH")) {
		t.Fatal("sealed blob holds plain text")
	}
	a, err := portal.OpenAnswers(key, sealed, s.TenantID, s.ClientID, s.ID)
	if err != nil || a["preferred_name"] != "SYNTH Sam" {
		t.Fatal("open failed")
	}
	if _, err := portal.OpenAnswers(key, sealed, s.TenantID, s.ClientID, portalfixtures.NewID()); err == nil {
		t.Fatal("opened under another submission")
	}
	if _, err := portal.OpenAnswers(fieldKey(t), sealed, s.TenantID, s.ClientID, s.ID); err == nil {
		t.Fatal("opened with another key")
	}
	b := portal.BookingRequest{ID: portalfixtures.NewID(), TenantID: portalfixtures.NewID(), RequesterName: "SYNTH N", RequesterContact: "SYNTH C"}
	n, c, err := portal.SealRequester(key, b)
	if err != nil {
		t.Fatal(err)
	}
	got := portal.BookingRequest{ID: b.ID, TenantID: b.TenantID}
	if err := portal.OpenRequester(key, n, c, &got); err != nil || got.RequesterName != "SYNTH N" || got.RequesterContact != "SYNTH C" {
		t.Fatal("requester round trip")
	}
	swapped := portal.BookingRequest{ID: b.ID, TenantID: b.TenantID}
	if err := portal.OpenRequester(key, c, n, &swapped); err == nil {
		t.Fatal("swapped name and contact opened")
	}
}

func TestNothingPrintsData(t *testing.T) {
	s := portal.Submission{ID: "SYNTH-id", Answers: portalfixtures.SampleAnswers()}
	b := portal.BookingRequest{ID: "SYNTH-id", RequesterName: "SYNTH Secret Name", RequesterContact: "SYNTH-secret@example.invalid"}
	l := portal.Link{ID: "SYNTH-id", SubjectID: "SYNTH-client", TokenHash: []byte("SYNTH-hash")}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	log.Info("x", "s", s, "b", b, "l", l, "a", s.Answers)
	out := fmt.Sprintf("%v %+v %#v %v %+v %#v %v %#v %v %s", s, s, s, b, b, b, l, l, s.Answers, buf.String())
	for _, secret := range []string{"SYNTH Sam", "SYNTH Secret Name", "SYNTH-secret", "SYNTH-client", "SYNTH-hash", "Evening"} {
		if strings.Contains(out, secret) {
			t.Fatalf("printed output carries %q", secret)
		}
	}
}

func TestSettingsDefs(t *testing.T) {
	defs := portal.Settings()
	if len(defs) != 5 {
		t.Fatalf("%d defs", len(defs))
	}
	want := map[string]string{
		portal.SettingEnabled: "false", portal.SettingSelfBooking: "false",
		portal.SettingBirthDateCheck: "true", portal.SettingLinkLifetimeDays: "7", portal.SettingLockAfterTries: "5",
	}
	for _, d := range defs {
		if want[d.Key] != d.Default || d.Label == "" || d.Help == "" || d.Module() != "portal" {
			t.Errorf("def %s", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("default of %s fails its check", d.Key)
		}
	}
	reg := settings.NewRegistry()
	if err := reg.Register(defs...); err != nil {
		t.Fatal(err)
	}
	life, _ := reg.Def(portal.SettingLinkLifetimeDays)
	if _, err := life.Check("31"); err == nil {
		t.Fatal("31 days allowed")
	}
	lock, _ := reg.Def(portal.SettingLockAfterTries)
	if _, err := lock.Check("2"); err == nil {
		t.Fatal("2 tries allowed")
	}
}

func TestFieldsAndManifest(t *testing.T) {
	portal.RegisterFields()
	portal.RegisterFields()
	names := portal.FieldNames()
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Fatalf("repeated field %s", n)
		}
		seen[n] = true
		if _, ok := phiguard.ClassOf(n); !ok {
			t.Fatalf("field %s not registered", n)
		}
	}
	for n, c := range map[string]phiguard.Class{
		"portal.link.token_hash": phiguard.P3, "portal.submission.answers": phiguard.P2,
		"portal.booking_request.requester_contact": phiguard.P1, "portal.link.subject_id": phiguard.P1,
	} {
		if got, _ := phiguard.ClassOf(n); got != c {
			t.Errorf("%s class %v", n, got)
		}
	}
	m := portal.Manifest()
	if m.Name != "portal" || len(m.Fields) != len(names) || len(m.Events) == 0 || len(m.OutsideServices) != 0 {
		t.Fatal("manifest")
	}
}

func TestMemoryStoreLinks(t *testing.T) {
	ctx := context.Background()
	m, err := portal.NewMemoryStore(fieldKey(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := portal.NewMemoryStore(make([]byte, 16)); err == nil {
		t.Fatal("short key accepted")
	}
	tenant, other := portalfixtures.NewID(), portalfixtures.NewID()
	now := time.Now()
	f := portalfixtures.SampleForm(tenant, now)
	if err := m.InsertForm(ctx, f); err != nil {
		t.Fatal(err)
	}
	// The store does not judge a link's ref: its purpose's CheckRef does,
	// before the link is made (8006 dropped the foreign key to the forms).
	bare, _ := portalfixtures.Link(tenant, portalfixtures.NewID(), "", portalfixtures.NewID(), now, time.Hour)
	if err := m.InsertLink(ctx, bare); err != nil {
		t.Fatalf("link with no ref: %v", err)
	}
	l, tok := portalfixtures.Link(tenant, portalfixtures.NewID(), f.ID, portalfixtures.NewID(), now, time.Hour)
	if err := m.InsertLink(ctx, l); err != nil {
		t.Fatal(err)
	}
	if err := m.InsertLink(ctx, l); !errors.Is(err, portal.ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	hash, _ := portal.HashToken(tok)
	if got, err := m.LinkByTokenHash(ctx, tenant, hash); err != nil || got.ID != l.ID {
		t.Fatal("by hash")
	}
	if _, err := m.LinkByTokenHash(ctx, other, hash); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic sees link by hash")
	}
	if _, err := m.LinkByID(ctx, other, l.ID); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic sees link by id")
	}
	if err := m.UseLink(ctx, other, l.ID, now); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic uses link")
	}
	if err := m.RevokeLink(ctx, other, l.ID, now); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic revokes link")
	}
	// Concurrent use: one wins.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m.UseLink(ctx, tenant, l.ID, now) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d uses won", wins.Load())
	}
	if _, _, err := m.RecordFailedCheck(ctx, tenant, l.ID, now, 3); !errors.Is(err, portal.ErrLinkUnusable) {
		t.Fatal("failed check on used link")
	}
	// Lock after N.
	l2, _ := portalfixtures.Link(tenant, portalfixtures.NewID(), f.ID, portalfixtures.NewID(), now, time.Hour)
	_ = m.InsertLink(ctx, l2)
	for i := 1; i <= 3; i++ {
		n, locked, err := m.RecordFailedCheck(ctx, tenant, l2.ID, now, 3)
		if err != nil || n != i || locked != (i == 3) {
			t.Fatalf("try %d: %d %v %v", i, n, locked, err)
		}
	}
	if err := m.UseLink(ctx, tenant, l2.ID, now); !errors.Is(err, portal.ErrLinkUnusable) {
		t.Fatal("locked link used")
	}
	// Expired.
	l3, _ := portalfixtures.Link(tenant, portalfixtures.NewID(), f.ID, portalfixtures.NewID(), now, time.Hour)
	_ = m.InsertLink(ctx, l3)
	if err := m.UseLink(ctx, tenant, l3.ID, now.Add(time.Hour)); !errors.Is(err, portal.ErrLinkUnusable) {
		t.Fatal("expired link used")
	}
	if err := m.RevokeLink(ctx, tenant, l3.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeLink(ctx, tenant, l3.ID, now.Add(time.Minute)); err != nil {
		t.Fatal("second revoke")
	}
	got, _ := m.LinkByID(ctx, tenant, l3.ID)
	if got.RevokedAt == nil || !got.RevokedAt.Equal(now.UTC().Truncate(time.Microsecond)) {
		t.Fatal("revoke time moved")
	}
}

func TestMemoryStoreSubmissionsAndBookings(t *testing.T) {
	ctx := context.Background()
	m, _ := portal.NewMemoryStore(fieldKey(t))
	tenant, other, client, staff := portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID()
	now := time.Now()
	f := portalfixtures.SampleForm(tenant, now)
	if err := m.InsertForm(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := m.InsertForm(ctx, portal.Form{ID: portalfixtures.NewID(), TenantID: tenant, Name: f.Name, Version: 1, Fields: f.Fields, CreatedAt: now}); !errors.Is(err, portal.ErrDuplicate) {
		t.Fatalf("same name and version: %v", err)
	}
	if _, err := m.FormByID(ctx, other, f.ID); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic sees form")
	}
	l, _ := portalfixtures.Link(tenant, client, f.ID, staff, now, time.Hour)
	_ = m.InsertLink(ctx, l)
	sub := portal.Submission{ID: portalfixtures.NewID(), TenantID: tenant, LinkID: l.ID, ClientID: client, FormID: f.ID,
		FormVersion: 1, Answers: portalfixtures.SampleAnswers(), SubmittedAt: now, Synthetic: true}
	wrongClient := sub
	wrongClient.ClientID = portalfixtures.NewID()
	if err := m.Submit(ctx, wrongClient); !errors.Is(err, portal.ErrLinkUnusable) {
		t.Fatalf("other client's link: %v", err)
	}
	if err := m.Submit(ctx, sub); err != nil {
		t.Fatal(err)
	}
	again := sub
	again.ID = portalfixtures.NewID()
	if err := m.Submit(ctx, again); !errors.Is(err, portal.ErrLinkUnusable) {
		t.Fatalf("second submission: %v", err)
	}
	if _, err := m.SubmissionByID(ctx, other, sub.ID); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic reads submission")
	}
	if list, _ := m.SubmissionsForClient(ctx, other, client); len(list) != 0 {
		t.Fatal("other clinic lists submission")
	}
	got, err := m.SubmissionByID(ctx, tenant, sub.ID)
	if err != nil || got.Answers["contact_time"] != "SYNTH Evening" {
		t.Fatal("submission round trip")
	}

	b := portalfixtures.BookingRequest(tenant, staff, portalfixtures.NewID(), now.Add(time.Hour), now)
	if err := m.InsertBookingRequest(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BookingRequestByID(ctx, other, b.ID); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic reads request")
	}
	if list, _ := m.BookingRequests(ctx, other, ""); len(list) != 0 {
		t.Fatal("other clinic lists request")
	}
	if err := m.DecideBookingRequest(ctx, other, b.ID, portal.StatusConfirmed, staff, portalfixtures.NewID(), now); !errors.Is(err, portal.ErrNotFound) {
		t.Fatal("other clinic decides request")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		st := portal.StatusConfirmed
		if i%2 == 1 {
			st = portal.StatusDeclined
		}
		go func() {
			defer wg.Done()
			if m.DecideBookingRequest(ctx, tenant, b.ID, st, staff, apptFor(st), now) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d decisions won", wins.Load())
	}
	if list, _ := m.BookingRequests(ctx, tenant, portal.StatusPending); len(list) != 0 {
		t.Fatal("still pending")
	}
	if _, err := m.BookingRequests(ctx, tenant, "bogus"); !errors.Is(err, portal.ErrInvalid) {
		t.Fatal("bogus status filter")
	}
}

// apptFor is the appointment id a decision to status carries.
func apptFor(status string) string {
	if status == portal.StatusConfirmed {
		return portalfixtures.NewID()
	}
	return ""
}

func TestLinksForSubjectIsolation(t *testing.T) {
	ctx := context.Background()
	m, _ := portal.NewMemoryStore(fieldKey(t))
	tenant, other, client := portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID()
	now := time.Now()
	f := portalfixtures.SampleForm(tenant, now)
	_ = m.InsertForm(ctx, f)
	for i := 0; i < 2; i++ {
		l, _ := portalfixtures.Link(tenant, client, f.ID, portalfixtures.NewID(), now.Add(time.Duration(i)*time.Minute), time.Hour)
		if err := m.InsertLink(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := m.LinksForSubject(ctx, tenant, client); err != nil || len(got) != 2 || !got[0].CreatedAt.Before(got[1].CreatedAt) {
		t.Fatalf("links: %v %d", err, len(got))
	}
	if got, _ := m.LinksForSubject(ctx, other, client); len(got) != 0 {
		t.Fatal("other clinic sees links")
	}
	if _, err := m.LinksForSubject(ctx, tenant, "x"); !errors.Is(err, portal.ErrInvalid) {
		t.Fatal("bad client id")
	}
}
