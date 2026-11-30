package mileage

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

type fixture struct {
	svc                 *Service
	store               *MemoryStore
	chain               *audit.MemoryStore
	now                 time.Time
	tenant              string
	cfg                 Config
	office, drvA, drvB  authz.Actor
	vendor              authz.Actor
	refType, refID, bad string
}

func uid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	anchor, _ := parseDate("2026-11-18")
	f := &fixture{store: NewMemoryStore(), chain: audit.NewMemoryStore(), now: time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC),
		tenant: uid(t), cfg: Config{Unit: UnitKm, Rate: 600, Commute: 40, Pay: Biweekly, Anchor: anchor, Loc: time.UTC}}
	dir := users.NewMemoryStore()
	mk := func(r authz.Role, name string) authz.Actor {
		a := authz.Actor{TenantID: f.tenant, UserID: uid(t), Role: r, MFAVerified: true}
		if err := dir.Create(context.Background(), users.User{ID: a.UserID, TenantID: f.tenant, Email: name + "@example.invalid",
			DisplayName: "SYNTH " + name, Role: r, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	f.office, f.drvA, f.drvB, f.vendor = mk(authz.RoleAdmin, "office"), mk(authz.RoleFrontDesk, "alpha"), mk(authz.RoleMaintenanceTech, "bravo"), mk(authz.RoleVendor, "vendor")
	f.refType, f.refID, f.bad = "construction.site", uid(t), uid(t)
	svc, err := New(Deps{Store: f.store, Writer: audit.NewWriter(f.chain), FieldKey: bytes.Repeat([]byte{5}, 32), Driver: DefaultDriver,
		Config: func(context.Context, string) (Config, error) { return f.cfg, nil }, Staff: dir,
		RefOK: func(_ context.Context, _ authz.Actor, typ, id string) error {
			if typ == f.refType && id == f.refID {
				return nil
			}
			return ErrNotFound
		},
		Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func codeOf(err error) phiguard.Code { return phiguard.ClientOf(err).Code }

func trip(date string, tenths int) TripInput {
	return TripInput{Date: date, Tenths: tenths, From: "SYNTH home", To: "SYNTH site", Purpose: Purposes[0]}
}

func (f *fixture) add(t *testing.T, a authz.Actor, in TripInput) Trip {
	t.Helper()
	f.now = f.now.Add(time.Minute) // trips are ordered by when they were logged
	tr, err := f.svc.AddTrip(context.Background(), a, in)
	if err != nil {
		t.Fatalf("add trip: %v", err)
	}
	return tr
}

func TestPeriods(t *testing.T) {
	anchor, _ := parseDate("2026-11-04")
	c := Config{Pay: Biweekly, Anchor: anchor}
	for in, want := range map[string]Period{
		"2026-11-04": {"2026-11-04", "2026-11-17"}, "2026-11-17": {"2026-11-04", "2026-11-17"},
		"2026-11-30": {"2026-11-18", "2026-12-01"}, "2026-11-01": {"2026-10-21", "2026-11-03"},
	} {
		d, _ := parseDate(in)
		if got := c.PeriodFor(d); got != want {
			t.Errorf("biweekly %s = %v, want %v", in, got, want)
		}
	}
	c.Pay = Semimonthly
	d, _ := parseDate("2026-02-20")
	if got := c.PeriodFor(d); got != (Period{"2026-02-16", "2026-02-28"}) {
		t.Errorf("semimonthly %v", got)
	}
	c.Pay = Weekly
	if _, ok := c.periodOf("2026-11-05"); ok {
		t.Error("a mid-period date started a period")
	}
}

func TestAmountRoundsToCents(t *testing.T) {
	// 12.5 km at 0.605 = 7.5625 -> 7.56; 0.1 km at 0.600 = 0.06.
	if Amount(125, 605) != 7560 || Amount(1, 600) != 60 || Amount(0, 600) != 0 || Amount(15, 333) != 500 {
		t.Fatalf("amounts %d %d %d", Amount(125, 605), Amount(1, 600), Amount(15, 333))
	}
}

func TestCommuteComesOffEachDayInOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Day one: 25 km, then 30 km, then 10 km; the 40 km commute takes all
	// of the first and 15 of the second.
	a1 := f.add(t, f.drvA, trip("2026-11-30", 250))
	a2 := f.add(t, f.drvA, trip("2026-11-30", 300))
	a3 := f.add(t, f.drvA, trip("2026-11-30", 100))
	// Day two: one 100 km trip; another person the same day has their own.
	b1 := f.add(t, f.drvA, trip("2026-11-29", 1000))
	f.add(t, f.drvB, trip("2026-11-30", 50))
	v, err := f.svc.MyPeriod(ctx, f.drvA, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Period != (Period{"2026-11-18", "2026-12-01"}) || len(v.Trips) != 4 {
		t.Fatalf("period %+v, %d trips", v.Period, len(v.Trips))
	}
	got := map[string]Claim{}
	for _, c := range v.Claims {
		got[c.TripID] = c
	}
	want := map[string][2]int{a1.ID: {250, 0}, a2.ID: {150, 150}, a3.ID: {0, 100}, b1.ID: {400, 600}}
	for id, w := range want {
		if got[id].Commute != w[0] || got[id].Claim != w[1] {
			t.Errorf("trip %s claim %+v, want commute %d claim %d", id, got[id], w[0], w[1])
		}
	}
	if got[b1.ID].Amount != 36000 {
		t.Errorf("60 km at 0.60 = %d thousandths", got[b1.ID].Amount)
	}
	// From and to are sealed in the store.
	row, _ := f.store.GetTrip(ctx, f.tenant, a1.ID)
	if bytes.Contains(row.Sealed, []byte("SYNTH")) {
		t.Fatal("places stored in the clear")
	}
}

func TestEditVoidPayAndExport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.add(t, f.drvA, trip("2026-11-30", 600))
	if _, err := f.svc.UpdateTrip(ctx, f.drvB, a.ID, 1, trip("2026-11-30", 700)); codeOf(err) != phiguard.ErrNotFound {
		t.Fatalf("another driver edits: %v", err)
	}
	if _, err := f.svc.UpdateTrip(ctx, f.drvA, a.ID, 2, trip("2026-11-30", 700)); codeOf(err) != CodeConflict {
		t.Fatalf("stale: %v", err)
	}
	up, err := f.svc.UpdateTrip(ctx, f.drvA, a.ID, 1, trip("2026-11-30", 700))
	if err != nil || up.Tenths != 700 || up.Version != 2 {
		t.Fatalf("edit %v %+v", err, up)
	}
	x := f.add(t, f.drvA, trip("2026-11-28", 100))
	if _, err := f.svc.VoidTrip(ctx, f.drvA, x.ID, 1); err != nil {
		t.Fatal(err)
	}
	f.add(t, f.drvA, TripInput{Date: "2026-11-27", Tenths: 120, From: "=SYNTH(1)", To: "SYNTH yard", Purpose: "Supplier run", RefType: f.refType, RefID: f.refID})
	f.add(t, f.drvB, trip("2026-11-30", 900))

	p, sum, err := f.svc.Summary(ctx, f.office, "2026-11-18")
	if err != nil || p.End != "2026-12-01" || len(sum) != 2 {
		t.Fatalf("summary %v %+v", err, sum)
	}
	alpha := sum[0]
	if alpha.Name != "SYNTH alpha" || alpha.Trips != 2 || alpha.Driven != 820 || alpha.Commute != 520 || alpha.Claim != 300 || alpha.Paid {
		t.Fatalf("alpha %+v", alpha)
	}
	if _, _, err := f.svc.Summary(ctx, f.drvA, ""); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("driver summary: %v", err)
	}
	n, err := f.svc.MarkPaid(ctx, f.office, f.drvA.UserID, "2026-11-18")
	if err != nil || n != 2 {
		t.Fatalf("paid %v %d", err, n)
	}
	// The rate changes; what was paid keeps its rate.
	f.cfg.Rate = 700
	_, sum, _ = f.svc.Summary(ctx, f.office, "2026-11-18")
	if !sum[0].Paid || sum[0].Amount != Amount(300, 600) || sum[1].Paid || sum[1].Amount != Amount(500, 700) {
		t.Fatalf("after pay %+v", sum)
	}
	if _, err := f.svc.UpdateTrip(ctx, f.drvA, a.ID, 3, trip("2026-11-30", 1)); codeOf(err) != CodeConflict {
		t.Fatalf("edit a paid trip: %v", err)
	}
	file, err := f.svc.Export(ctx, f.office, "2026-11-18")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(file)), "\r\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "date,staff_name,from,to,purpose,km_driven") {
		t.Fatalf("file %q", file)
	}
	if !strings.Contains(string(file), "'=SYNTH(1)") || strings.Contains(string(file), "voided") {
		t.Fatalf("file guards %q", file)
	}
}

func TestTripChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	bad := map[string]TripInput{
		"future":     trip("2026-12-01", 10),
		"zero":       trip("2026-11-30", 0),
		"too far":    trip("2026-11-30", MaxTenths+1),
		"purpose":    {Date: "2026-11-30", Tenths: 10, Purpose: "Fishing"},
		"half ref":   {Date: "2026-11-30", Tenths: 10, Purpose: Purposes[0], RefType: f.refType},
		"other ref":  {Date: "2026-11-30", Tenths: 10, Purpose: Purposes[0], RefType: f.refType, RefID: f.bad},
		"long place": {Date: "2026-11-30", Tenths: 10, Purpose: Purposes[0], From: strings.Repeat("a", MaxPlace+1)},
	}
	for name, in := range bad {
		if _, err := f.svc.AddTrip(ctx, f.drvA, in); codeOf(err) != phiguard.ErrInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.AddTrip(ctx, f.vendor, trip("2026-11-30", 10)); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("vendor: %v", err)
	}
	if _, err := f.svc.MyPeriod(ctx, f.drvA, "2026-11-19"); codeOf(err) != phiguard.ErrInvalid {
		t.Fatalf("mid-period start: %v", err)
	}
}

func TestSettingsDeclared(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Settings() {
		if !strings.HasPrefix(d.Key, ModuleName+".") || seen[d.Key] {
			t.Errorf("setting %q", d.Key)
		}
		seen[d.Key] = true
	}
	if len(seen) != 5 {
		t.Fatalf("%d settings", len(seen))
	}
}

// Office staff do the office's mileage work only where the build says so.
func TestOfficeRoles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, _, err := f.svc.Summary(ctx, f.drvA, ""); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk without Office: %v", err)
	}
	f.svc.d.Office = func(r authz.Role) bool { return r == authz.RoleFrontDesk }
	if _, _, err := f.svc.Summary(ctx, f.drvA, ""); err != nil {
		t.Fatalf("front desk with Office: %v", err)
	}
	if _, _, err := f.svc.Summary(ctx, f.drvB, ""); codeOf(err) != phiguard.ErrForbidden {
		t.Fatalf("crew: %v", err)
	}
}
