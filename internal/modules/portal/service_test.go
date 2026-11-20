package portal_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/phiguard"
)

func TestNewServiceRequiresParts(t *testing.T) {
	store, _ := portal.NewMemoryStore(fieldKey(t))
	w := audit.NewWriter(audit.NewMemoryStore())
	b := portalfixtures.BirthDates{}
	set := newSettings(t)
	for name, c := range map[string]portal.Config{
		"no store":       {BirthDates: b, Writer: w, Settings: set},
		"no births":      {Store: store, Writer: w, Settings: set},
		"no writer":      {Store: store, BirthDates: b, Settings: set},
		"no settings":    {Store: store, BirthDates: b, Writer: w},
		"unregistered":   {Store: store, BirthDates: b, Writer: w, Settings: emptySettings()},
		"settings store": {Store: store, BirthDates: b, Writer: w, Settings: noStoreSettings(t)},
	} {
		if _, err := portal.NewService(c); err == nil {
			t.Errorf("%s: NewService succeeded", name)
		}
	}
}

func TestMakeLinkDenyByDefault(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// No gate at all.
	svc, err := portal.NewService(portal.Config{Store: e.store, BirthDates: portalfixtures.BirthDates{},
		Writer: audit.NewWriter(e.chain), Settings: e.set})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.MakeLink(ctx, e.staff, e.client, portal.PurposeIntake, 0); !errors.Is(err, portal.ErrForbidden) {
		t.Fatalf("no gate: %v", err)
	}
	// Gate says no.
	e.gate.allow = map[portal.StaffOp]bool{}
	if _, _, err := e.svc.MakeLink(ctx, e.staff, e.client, portal.PurposeIntake, 0); !errors.Is(err, portal.ErrForbidden) {
		t.Fatalf("gate no: %v", err)
	}
	// Disabled or idless actors never reach the gate.
	e.gate = allowAll()
	for _, a := range []authz.Actor{
		{TenantID: e.tenant, UserID: e.staff.UserID, Role: authz.RoleAdmin, Disabled: true},
		{TenantID: e.tenant, Role: authz.RoleAdmin},
		{UserID: e.staff.UserID, Role: authz.RoleAdmin},
	} {
		if _, _, err := e.svc.MakeLink(ctx, a, e.client, portal.PurposeIntake, 0); !errors.Is(err, portal.ErrForbidden) {
			t.Fatalf("actor %+v: %v", a.Role, err)
		}
	}
	if got := e.outcomes(e.tenant, portal.AuditLinkMade); len(got) < 3 || got[0] != portal.OutcomeDenied {
		t.Fatalf("denials not audited: %v", got)
	}
}

func TestMakeLinkLifetimeFromSettings(t *testing.T) {
	e := newEnv(t)
	tok, l := e.link()
	if tok == "" || l.TokenHash != nil {
		t.Fatal("token missing or hash handed back")
	}
	if got := l.ExpiresAt.Sub(l.CreatedAt); got != 7*24*time.Hour {
		t.Fatalf("default lifetime %v", got)
	}
	setVal(t, e.set, e.tenant, portal.SettingLinkLifetimeDays, "2")
	_, l = e.link()
	if got := l.ExpiresAt.Sub(l.CreatedAt); got != 48*time.Hour {
		t.Fatalf("set lifetime %v", got)
	}
	ctx := context.Background()
	for _, d := range []time.Duration{-time.Hour, portal.MaxLinkLifetime + time.Hour} {
		if _, _, err := e.svc.MakeLink(ctx, e.staff, e.client, portal.PurposeIntake, d); !errors.Is(err, portal.ErrBadRequest) {
			t.Fatalf("lifetime %v: %v", d, err)
		}
	}
	if _, _, err := e.svc.MakeLink(ctx, e.staff, e.client, "other", 0); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("purpose: %v", err)
	}
	if _, _, err := e.svc.MakeLink(ctx, e.staff, "not-a-uuid", portal.PurposeIntake, 0); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("client: %v", err)
	}
	e.noSecretInChain(tok)
}

func TestEveryLinkFailureIsTheSameError(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	used, _ := e.link()
	if _, err := e.svc.Submit(ctx, e.tenant, used, e.birth, e.form.ID, portalfixtures.SampleAnswers()); err != nil {
		t.Fatal(err)
	}
	revoked, rl := e.link()
	if err := e.svc.RevokeLink(ctx, e.staff, rl.ID); err != nil {
		t.Fatal(err)
	}
	unknownTok, _, _ := portal.NewToken()
	cases := map[string]struct{ tenant, token string }{
		"malformed":    {e.tenant, "abc"},
		"unknown":      {e.tenant, unknownTok},
		"used":         {e.tenant, used},
		"revoked":      {e.tenant, revoked},
		"other clinic": {e.other, used},
		"bad clinic":   {"x", used},
	}
	for name, c := range cases {
		_, err := e.svc.Check(ctx, c.tenant, c.token)
		if err != portal.ErrLinkRefused {
			t.Errorf("%s: %v", name, err)
		}
		if ce := phiguard.ClientOf(err); ce == nil || ce.Code != phiguard.ErrNotFound {
			t.Errorf("%s: code %v", name, ce)
		}
	}
	// Expired.
	exp, _ := e.link()
	e.clock.Advance(8 * 24 * time.Hour)
	if _, err := e.svc.Check(ctx, e.tenant, exp); err != portal.ErrLinkRefused {
		t.Fatalf("expired: %v", err)
	}
	reasons := map[string]bool{}
	for _, o := range e.outcomes(e.tenant, portal.AuditLinkCheck) {
		reasons[o] = true
	}
	for _, r := range []string{portal.ReasonNotFound, portal.ReasonUsed, portal.ReasonRevoked, portal.ReasonExpired} {
		if !reasons[r] {
			t.Errorf("reason %s not audited; have %v", r, reasons)
		}
	}
	e.noSecretInChain(used, revoked, unknownTok, exp)
}

func TestWrongBirthDateLocks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	setVal(t, e.set, e.tenant, portal.SettingLockAfterTries, "3")
	tok, l := e.link()
	wrong := e.birth.AddDate(0, 0, 1)
	for i := 0; i < 3; i++ {
		if _, err := e.svc.CheckBirthDate(ctx, e.tenant, tok, wrong); err != portal.ErrLinkRefused {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// Locked: even the right date is refused now.
	if _, err := e.svc.CheckBirthDate(ctx, e.tenant, tok, e.birth); err != portal.ErrLinkRefused {
		t.Fatalf("after lock: %v", err)
	}
	got, err := e.store.LinkByID(ctx, e.tenant, l.ID)
	if err != nil || got.LockedAt == nil || got.FailedChecks != 3 {
		t.Fatalf("link not locked: %v %d", err, got.FailedChecks)
	}
	if o := e.outcomes(e.tenant, portal.AuditLinkLocked); len(o) != 1 {
		t.Fatalf("lock audited %d times", len(o))
	}
	if o := e.outcomes(e.tenant, portal.AuditLinkCheck); count(o, portal.ReasonWrongBirthDate) != 3 || count(o, portal.ReasonLocked) != 1 {
		t.Fatalf("check outcomes %v", o)
	}
}

func TestRightBirthDateAnyLocation(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.link()
	loc := time.FixedZone("SYNTH", -10*3600)
	given := time.Date(1990, 4, 12, 23, 0, 0, 0, loc)
	if _, err := e.svc.CheckBirthDate(context.Background(), e.tenant, tok, given); err != nil {
		t.Fatalf("right date refused: %v", err)
	}
	if _, err := e.svc.CheckBirthDate(context.Background(), e.tenant, tok, time.Time{}); err != portal.ErrLinkRefused {
		t.Fatalf("zero date: %v", err)
	}
}

func TestNoBirthDateOnFileRefuses(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	other := portalfixtures.NewID()
	tok, _, err := e.svc.MakeLink(ctx, e.staff, other, portal.PurposeIntake, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CheckBirthDate(ctx, e.tenant, tok, e.birth); err != portal.ErrLinkRefused {
		t.Fatalf("no date on file: %v", err)
	}
	if o := e.outcomes(e.tenant, portal.AuditLinkCheck); count(o, portal.ReasonNoBirthDate) != 1 {
		t.Fatalf("outcomes %v", o)
	}
}

func TestBirthDateCheckOff(t *testing.T) {
	e := newEnv(t)
	setVal(t, e.set, e.tenant, portal.SettingBirthDateCheck, "false")
	tok, _ := e.link()
	if _, err := e.svc.CheckBirthDate(context.Background(), e.tenant, tok, time.Time{}); err != nil {
		t.Fatalf("check off: %v", err)
	}
	if o := e.outcomes(e.tenant, portal.AuditLinkCheck); count(o, portal.ReasonCheckOff) != 1 {
		t.Fatalf("outcomes %v", o)
	}
}

func TestPortalOffRefusesLinks(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.link()
	setVal(t, e.set, e.tenant, portal.SettingEnabled, "false")
	if e.svc.Enabled(context.Background(), e.tenant) {
		t.Fatal("still enabled")
	}
	if _, err := e.svc.CheckBirthDate(context.Background(), e.tenant, tok, e.birth); err != portal.ErrLinkRefused {
		t.Fatalf("portal off: %v", err)
	}
	if o := e.outcomes(e.tenant, portal.AuditLinkCheck); count(o, portal.ReasonPortalOff) != 1 {
		t.Fatalf("outcomes %v", o)
	}
	// A clinic that never set it is off.
	if e.svc.Enabled(context.Background(), portalfixtures.NewID()) {
		t.Fatal("default on")
	}
}

func TestSubmitOnceAndRead(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tok, l := e.link()
	sub, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers())
	if err != nil {
		t.Fatal(err)
	}
	if sub.LinkID != l.ID || sub.ClientID != e.client || !sub.Synthetic {
		t.Fatal("submission fields")
	}
	if _, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers()); err != portal.ErrLinkRefused {
		t.Fatalf("second submit: %v", err)
	}
	got, err := e.svc.Submission(ctx, e.staff, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Answers["preferred_name"] != "SYNTH Sam" {
		t.Fatal("answers did not round-trip")
	}
	statuses, err := e.svc.SubmissionStatuses(ctx, e.staff, e.client)
	if err != nil || len(statuses) != 1 || statuses[0].ID != sub.ID {
		t.Fatalf("statuses: %v %d", err, len(statuses))
	}
	if o := e.outcomes(e.tenant, portal.AuditSubmissionRead); len(o) != 1 || o[0] != portal.OutcomeAllowed {
		t.Fatalf("read audit %v", o)
	}
	e.noSecretInChain(tok, "SYNTH Sam")
}

func TestSubmitBadAnswersStoresNothing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tok, _ := e.link()
	bad := portalfixtures.SampleAnswers()
	delete(bad, "reason_for_visit")
	if _, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, bad); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("bad answers: %v", err)
	}
	// Another clinic's form.
	if _, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.otherFm.ID, portalfixtures.SampleAnswers()); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("other form: %v", err)
	}
	// The link still works.
	if _, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers()); err != nil {
		t.Fatalf("good submit after bad: %v", err)
	}
}

func TestSubmitConcurrentOneWins(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.link()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.svc.Submit(context.Background(), e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers()); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d submissions won", wins.Load())
	}
}

func TestStaffTenantIsolation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tok, l := e.link()
	sub, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers())
	if err != nil {
		t.Fatal(err)
	}
	outsider := authz.Actor{TenantID: e.other, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin}
	if _, err := e.svc.Submission(ctx, outsider, sub.ID); err != portal.ErrMissing {
		t.Fatalf("cross-clinic read: %v", err)
	}
	if err := e.svc.RevokeLink(ctx, outsider, l.ID); err != portal.ErrMissing {
		t.Fatalf("cross-clinic revoke: %v", err)
	}
	if list, err := e.svc.SubmissionStatuses(ctx, outsider, e.client); err != nil || len(list) != 0 {
		t.Fatalf("cross-clinic list: %v %d", err, len(list))
	}
}

func TestReadDeniedByGate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tok, _ := e.link()
	sub, err := e.svc.Submit(ctx, e.tenant, tok, e.birth, e.form.ID, portalfixtures.SampleAnswers())
	if err != nil {
		t.Fatal(err)
	}
	e.gate.allow[portal.OpReadSubmission] = false
	if _, err := e.svc.Submission(ctx, e.staff, sub.ID); err != portal.ErrForbidden {
		t.Fatalf("gated read: %v", err)
	}
	if o := e.outcomes(e.tenant, portal.AuditSubmissionRead); len(o) != 1 || o[0] != portal.OutcomeDenied {
		t.Fatalf("audit %v", o)
	}
}

func booking(e *env) portal.BookingRequest {
	return portalfixtures.BookingRequest(e.tenant, portalfixtures.NewID(), portalfixtures.NewID(),
		e.clock.Now().Add(48*time.Hour), e.clock.Now())
}

func TestBookingRequests(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.RequestBooking(ctx, e.tenant, booking(e)); err != portal.ErrMissing {
		t.Fatalf("self-booking off: %v", err)
	}
	setVal(t, e.set, e.tenant, portal.SettingSelfBooking, "true")
	b, err := e.svc.RequestBooking(ctx, e.tenant, booking(e))
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != portal.StatusPending || !b.Synthetic {
		t.Fatal("not pending")
	}
	bad := booking(e)
	bad.RequesterName = ""
	if _, err := e.svc.RequestBooking(ctx, e.tenant, bad); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("bad request: %v", err)
	}
	list, err := e.svc.BookingRequests(ctx, e.staff, portal.StatusPending)
	if err != nil || len(list) != 1 || list[0].RequesterName != "SYNTH Requester" {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if err := e.svc.DecideBooking(ctx, e.staff, b.ID, portal.StatusDeclined); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DecideBooking(ctx, e.staff, b.ID, portal.StatusConfirmed); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("decided twice: %v", err)
	}
	outsider := authz.Actor{TenantID: e.other, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin}
	if err := e.svc.DecideBooking(ctx, outsider, b.ID, portal.StatusConfirmed); err != portal.ErrMissing {
		t.Fatalf("cross-clinic decide: %v", err)
	}
	e.noSecretInChain("SYNTH Requester", "SYNTH-requester@example.invalid")
}

func count(list []string, v string) int {
	n := 0
	for _, x := range list {
		if x == v {
			n++
		}
	}
	return n
}
