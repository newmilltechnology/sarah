package taskssvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthOther  = "7e7e7e7e-0000-4000-8000-000000000002"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthDesk   = "7e7e7e7e-0000-4000-8000-0000000000f1"
	synthClin   = "7e7e7e7e-0000-4000-8000-0000000000c1"
	synthTech   = "7e7e7e7e-0000-4000-8000-0000000000e1"
	synthVUser  = "7e7e7e7e-0000-4000-8000-0000000000b1"
	synthUnit   = "7e7e7e7e-0000-4000-8000-000000000u01"
	synthUnit2  = "7e7e7e7e-0000-4000-8000-000000000u02"
	synthCust   = "7e7e7e7e-0000-4000-8000-000000000d01"
)

var synthNow = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

var (
	admin = actor(synthAdmin, authz.RoleAdmin)
	desk  = actor(synthDesk, authz.RoleFrontDesk)
	clin  = actor(synthClin, authz.RoleClinician)
	tech  = actor(synthTech, authz.RoleMaintenanceTech)
	vuser = actor(synthVUser, authz.RoleVendor)
	stray = authz.Actor{TenantID: synthOther, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
)

type fixture struct {
	svc     *Service
	store   *MemoryStore
	log     *audit.MemoryStore
	now     time.Time
	changes []tasks.Status
	// unitsDenied are owner ids the owning module refuses.
	unitsDenied map[string]bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), log: audit.NewMemoryStore(), now: synthNow, unitsDenied: map[string]bool{}}
	reg := tasks.NewRegistry()
	rule := func(ctx context.Context, a authz.Actor, ownerID string) error {
		if f.unitsDenied[ownerID] {
			return errors.New("SYNTH refused")
		}
		return nil
	}
	if err := reg.AddOwner(tasks.Owner{Type: "property.unit", Label: "Unit work", Class: phiguard.P1, Categories: []string{"plumbing", "electrical"},
		Approval: true,
		Exists: func(ctx context.Context, tenantID, id string) error {
			if tenantID == synthTenant && (id == synthUnit || id == synthUnit2) {
				return nil
			}
			return errors.New("no such unit")
		},
		MayRead: rule, MayWrite: rule,
		Place: func(ctx context.Context, tenantID, id string) (tasks.Place, error) {
			return tasks.Place{Label: "SYNTH 1A", Street: "1 Example Way", City: "Testville"}, nil
		},
		Changed: func(ctx context.Context, it tasks.Item, from tasks.Status) { f.changes = append(f.changes, it.Status) },
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.AddOwner(tasks.Owner{Type: "office", Class: phiguard.P0,
		Exists: func(context.Context, string, string) error { return nil }, MayRead: rule, MayWrite: rule}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{synthAdmin, synthDesk, synthClin, synthTech} {
		f.store.AddUser(synthTenant, u, false, false)
	}
	f.store.AddUser(synthTenant, synthVUser, true, false)
	var err error
	f.svc, err = New(f.store, policies{}, audit.NewWriter(f.log), reg, func() time.Time { return f.now })
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func code(err error) phiguard.Code {
	if ce := phiguard.ClientOf(err); ce != nil {
		return ce.Code
	}
	return ""
}

func wantCode(t *testing.T, what string, err error, want phiguard.Code) {
	t.Helper()
	if got := code(err); got != want || (want == "" && err != nil) {
		t.Fatalf("%s: got %v (%q), want %q", what, err, got, want)
	}
}

// chain verifies the audit chain and that no event holds data: ids and
// fixed words only.
func chain(t *testing.T, log *audit.MemoryStore, tenant string) []audit.Event {
	t.Helper()
	all, _ := log.All(context.Background(), tenant)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	for _, e := range all {
		if e.ObjectID != "" && !ids.IsUUID(e.ObjectID) {
			t.Errorf("audit object id is not a uuid: %+v", e)
		}
		for _, v := range []string{e.Action, e.ObjectType, e.Outcome, e.Source} {
			if strings.ContainsAny(v, "0123456789@+") || strings.Contains(v, "SYNTH") {
				t.Errorf("audit event holds data: %+v", e)
			}
		}
	}
	return all
}

func has(events []audit.Event, action, outcome string) bool {
	for _, e := range events {
		if e.Action == action && e.Outcome == outcome {
			return true
		}
	}
	return false
}

func open(t *testing.T, f *fixture, in OpenInput) tasks.Item {
	t.Helper()
	it, err := f.svc.Open(context.Background(), admin, in)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return it
}

func unitInput() OpenInput {
	return OpenInput{OwnerType: "property.unit", OwnerID: synthUnit, Category: "plumbing", Title: "SYNTH leaking tap",
		Priority: tasks.Normal}
}

func TestOpenWaitsForApprovalUnlessEmergency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	it := open(t, f, unitInput())
	if it.Status != tasks.Pending || it.CreatedBy != synthAdmin || !it.Synthetic {
		t.Fatalf("opened %+v", it)
	}
	in := unitInput()
	in.Emergency = true
	if em := open(t, f, in); em.Status != tasks.Open {
		t.Fatalf("emergency %+v", em)
	}
	off := OpenInput{OwnerType: "office", OwnerID: "front-room", Title: "SYNTH restock", Priority: tasks.Low}
	if o := open(t, f, off); o.Status != tasks.Open {
		t.Fatalf("owner without approval %+v", o)
	}
	bad := unitInput()
	bad.Category = "pest"
	_, err := f.svc.Open(ctx, admin, bad)
	wantCode(t, "category not the owner's", err, phiguard.ErrInvalid)
	bad = unitInput()
	bad.OwnerID = "7e7e7e7e-0000-4000-8000-000000000u99"
	_, err = f.svc.Open(ctx, admin, bad)
	wantCode(t, "missing owner", err, phiguard.ErrNotFound)
	bad = unitInput()
	bad.OwnerType = "nothing.here"
	_, err = f.svc.Open(ctx, admin, bad)
	wantCode(t, "unknown owner type", err, phiguard.ErrNotFound)
	f.unitsDenied[synthUnit] = true
	_, err = f.svc.Open(ctx, admin, unitInput())
	wantCode(t, "owner's rule", err, phiguard.ErrForbidden)
	_, err = f.svc.Open(ctx, stray, unitInput())
	wantCode(t, "other tenant", err, phiguard.ErrNotFound)
	_, err = f.svc.Open(ctx, tech, unitInput())
	wantCode(t, "field role through staff call", err, phiguard.ErrForbidden)
	// A clinician off the care team may not write P1.
	_, err = f.svc.Open(ctx, clin, OpenInput{OwnerType: "property.unit", OwnerID: synthUnit2, Title: "SYNTH x", Priority: tasks.Low})
	wantCode(t, "clinician P1 write", err, phiguard.ErrForbidden)
	ev := chain(t, f.log, synthTenant)
	if !has(ev, ActionItemOpen, OutcomeAllowed) || !has(ev, ActionItemOpen, OutcomeDenied) {
		t.Error("open not audited")
	}
}

func TestApproveDeclineAssignAndMove(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	it := open(t, f, unitInput())

	_, err := f.svc.MoveItem(ctx, admin, it.ID, Move{To: tasks.Open})
	wantCode(t, "pending to open by move", err, phiguard.ErrInvalid)
	_, err = f.svc.Approve(ctx, desk, it.ID, Assignee{UserID: synthTech})
	wantCode(t, "desk approves", err, phiguard.ErrForbidden)
	_, err = f.svc.Approve(ctx, admin, it.ID, Assignee{UserID: synthVUser})
	wantCode(t, "assign a vendor-role user directly", err, phiguard.ErrInvalid)
	_, err = f.svc.Approve(ctx, admin, it.ID, Assignee{UserID: synthTech, VendorID: synthTech})
	wantCode(t, "two assignees", err, phiguard.ErrInvalid)
	got, err := f.svc.Approve(ctx, admin, it.ID, Assignee{UserID: synthTech})
	wantCode(t, "approve", err, "")
	if got.Status != tasks.Open || got.AssigneeUserID != synthTech {
		t.Fatalf("approved %+v", got)
	}
	_, err = f.svc.Approve(ctx, admin, it.ID, Assignee{UserID: synthTech})
	wantCode(t, "approve twice", err, phiguard.ErrInvalid)

	_, err = f.svc.MoveItem(ctx, desk, it.ID, Move{To: tasks.Scheduled})
	wantCode(t, "scheduled without a time", err, phiguard.ErrInvalid)
	at := synthNow.Add(48 * time.Hour)
	due := synthNow.Add(72 * time.Hour)
	got, err = f.svc.MoveItem(ctx, desk, it.ID, Move{To: tasks.Scheduled, ScheduledFor: at, DueAt: &due, Priority: tasks.Urgent})
	wantCode(t, "schedule", err, "")
	if got.ScheduledFor == nil || !got.ScheduledFor.Equal(at) || got.DueAt == nil || got.Priority != tasks.Urgent {
		t.Fatalf("scheduled %+v", got)
	}
	got, err = f.svc.MoveItem(ctx, desk, it.ID, Move{To: tasks.Scheduled, ClearDue: true})
	wantCode(t, "edit without a status change", err, "")
	if got.DueAt != nil || got.ScheduledFor == nil {
		t.Fatalf("due cleared %+v", got)
	}
	got, err = f.svc.MoveItem(ctx, desk, it.ID, Move{To: tasks.Done})
	wantCode(t, "done", err, "")
	if got.ClosedAt == nil || got.ScheduledFor != nil {
		t.Fatalf("done %+v", got)
	}
	_, err = f.svc.MoveItem(ctx, desk, it.ID, Move{To: tasks.Done})
	wantCode(t, "final stays final", err, phiguard.ErrInvalid)
	_, err = f.svc.Assign(ctx, admin, it.ID, Assignee{UserID: synthAdmin})
	wantCode(t, "assign a final item", err, phiguard.ErrInvalid)

	dec := open(t, f, unitInput())
	_, err = f.svc.Decline(ctx, admin, dec.ID, "")
	wantCode(t, "decline without reason", err, phiguard.ErrInvalid)
	got, err = f.svc.Decline(ctx, admin, dec.ID, "SYNTH resident to handle")
	wantCode(t, "decline", err, "")
	if got.Status != tasks.Declined || got.ClosedAt == nil {
		t.Fatalf("declined %+v", got)
	}
	if want := []tasks.Status{tasks.Open, tasks.Scheduled, tasks.Done, tasks.Declined}; len(f.changes) != len(want) {
		t.Fatalf("owner told of %v, want %v", f.changes, want)
	}
	f.unitsDenied[synthUnit] = true
	_, err = f.svc.Get(ctx, admin, it.ID)
	wantCode(t, "owner refuses read", err, phiguard.ErrNotFound)
	ev := chain(t, f.log, synthTenant)
	for _, a := range []string{ActionItemApprove, ActionItemMove, ActionItemDecline} {
		if !has(ev, a, OutcomeAllowed) {
			t.Errorf("%s not audited", a)
		}
	}
}

func TestListByOwnerAndFilters(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := open(t, f, unitInput())
	f.now = f.now.Add(time.Minute)
	in := unitInput()
	in.OwnerID = synthUnit2
	b := open(t, f, in)
	list, err := f.svc.List(ctx, desk, Filter{OwnerType: "property.unit"})
	wantCode(t, "list", err, "")
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("newest first: %+v", list)
	}
	f.unitsDenied[synthUnit2] = true
	list, _ = f.svc.List(ctx, desk, Filter{OwnerType: "property.unit"})
	if len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("owner rule filters the list: %+v", list)
	}
	_, err = f.svc.List(ctx, desk, Filter{OwnerType: "property.unit", OwnerID: synthUnit2})
	wantCode(t, "list a refused owner", err, phiguard.ErrNotFound)
	_, err = f.svc.List(ctx, desk, Filter{})
	wantCode(t, "no owner type", err, phiguard.ErrInvalid)
	_, err = f.svc.List(ctx, desk, Filter{OwnerType: "property.unit", Statuses: []tasks.Status{"lost"}})
	wantCode(t, "bad status", err, phiguard.ErrInvalid)
	list, _ = f.svc.List(ctx, desk, Filter{OwnerType: "property.unit", Statuses: []tasks.Status{tasks.Open}})
	if len(list) != 0 {
		t.Fatalf("status filter: %+v", list)
	}
}

func TestCommentsSharedAndNot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	it := open(t, f, unitInput())
	if _, err := f.svc.AddComment(ctx, desk, it.ID, "SYNTH staff only", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, desk, it.ID, "SYNTH we will come Tuesday", true); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.AddComment(ctx, desk, it.ID, "  ", true)
	wantCode(t, "blank comment", err, phiguard.ErrInvalid)
	cs, err := f.svc.Comments(ctx, desk, it.ID)
	if err != nil || len(cs) != 2 {
		t.Fatalf("comments %v %v", cs, err)
	}
	if !has(chain(t, f.log, synthTenant), ActionCommentAdd, OutcomeAllowed) {
		t.Error("comment not audited")
	}
}

func TestAssigneeSeesOnlyTheirLiveWork(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v, err := f.svc.CreateVendor(ctx, admin, VendorInput{Name: "SYNTH Pipes Co", Trade: "plumbing", Phone: "+12025550199"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreateVendor(ctx, admin, VendorInput{Name: "SYNTH Odd Co", Trade: "pest"})
	wantCode(t, "trade not registered", err, phiguard.ErrInvalid)
	_, err = f.svc.CreateVendor(ctx, desk, VendorInput{Name: "SYNTH Desk Co"})
	wantCode(t, "desk adds vendor", err, phiguard.ErrForbidden)

	mine := open(t, f, unitInput())
	theirs := open(t, f, unitInput())
	pending := open(t, f, unitInput())
	if _, err := f.svc.Approve(ctx, admin, mine.ID, Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Approve(ctx, admin, theirs.ID, Assignee{VendorID: v.ID}); err != nil {
		t.Fatal(err)
	}

	work, err := f.svc.MyWork(ctx, tech)
	if err != nil || len(work) != 1 || work[0].ID != mine.ID || !work[0].AssignedToMe || work[0].Place.Label != "SYNTH 1A" {
		t.Fatalf("tech work %+v %v", work, err)
	}
	_, err = f.svc.MyItem(ctx, tech, theirs.ID)
	wantCode(t, "tech reads vendor's", err, phiguard.ErrNotFound)
	_, err = f.svc.MyItem(ctx, tech, pending.ID)
	wantCode(t, "tech reads pending", err, phiguard.ErrNotFound)

	_, err = f.svc.MyWork(ctx, vuser)
	wantCode(t, "vendor user with no vendor", err, phiguard.ErrForbidden)
	wantCode(t, "add member", f.svc.AddVendorMember(ctx, admin, v.ID, synthVUser), "")
	wantCode(t, "add a staff user as member", f.svc.AddVendorMember(ctx, admin, v.ID, synthTech), phiguard.ErrInvalid)
	work, err = f.svc.MyWork(ctx, vuser)
	if err != nil || len(work) != 1 || work[0].ID != theirs.ID || work[0].AssignedToMe {
		t.Fatalf("vendor work %+v %v", work, err)
	}

	_, err = f.svc.MoveMine(ctx, tech, mine.ID, tasks.Cancelled)
	wantCode(t, "assignee cancels", err, phiguard.ErrInvalid)
	got, err := f.svc.MoveMine(ctx, tech, mine.ID, tasks.InProgress)
	if err != nil || got.Status != tasks.InProgress {
		t.Fatalf("start %+v %v", got, err)
	}
	if _, err := f.svc.CommentMine(ctx, tech, mine.ID, "SYNTH washer replaced"); err != nil {
		t.Fatal(err)
	}
	cs, err := f.svc.MyComments(ctx, tech, mine.ID)
	if err != nil || len(cs) != 1 || !cs[0].ByMe || cs[0].Shared {
		t.Fatalf("my comments %+v %v", cs, err)
	}
	if got, err = f.svc.MoveMine(ctx, tech, mine.ID, tasks.Done); err != nil || got.Status != tasks.Done {
		t.Fatalf("done %+v %v", got, err)
	}
	if work, _ = f.svc.MyWork(ctx, tech); len(work) != 0 {
		t.Fatalf("done work still listed %+v", work)
	}

	if _, err := f.svc.UpdateVendor(ctx, admin, v.ID, VendorInput{Name: v.Name, Trade: v.Trade}, true); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.MyWork(ctx, vuser)
	wantCode(t, "archived vendor", err, phiguard.ErrForbidden)
	_, err = f.svc.Approve(ctx, admin, pending.ID, Assignee{VendorID: v.ID})
	wantCode(t, "assign archived vendor", err, phiguard.ErrInvalid)

	disabled := tech
	disabled.Disabled = true
	_, err = f.svc.MyWork(ctx, disabled)
	wantCode(t, "disabled worker", err, phiguard.ErrForbidden)
	ev := chain(t, f.log, synthTenant)
	if !has(ev, ActionMineMove, OutcomeAllowed) || !has(ev, ActionMineRead, OutcomeDenied) {
		t.Error("assignee calls not audited")
	}
}

func TestRequesterFlowAndErase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ref := RequesterRef{TenantID: synthTenant, Requester: tasks.Requester{Kind: tasks.RequesterCustomer, ID: synthCust}}
	other := RequesterRef{TenantID: synthTenant, Requester: tasks.Requester{Kind: tasks.RequesterCustomer, ID: synthUnit2}}
	it, err := f.svc.OpenFor(ctx, ref, RequesterOpen{OwnerType: "property.unit", OwnerID: synthUnit, Category: "plumbing", Title: "SYNTH drip"})
	if err != nil || it.Status != tasks.Pending || it.Requester != ref.Requester || it.CreatedBy != "" {
		t.Fatalf("open for %+v %v", it, err)
	}
	em, err := f.svc.OpenFor(ctx, ref, RequesterOpen{OwnerType: "property.unit", OwnerID: synthUnit, Title: "SYNTH flood", Emergency: true})
	if err != nil || em.Status != tasks.Open || em.Priority != tasks.Urgent {
		t.Fatalf("emergency %+v %v", em, err)
	}
	_, err = f.svc.OpenFor(ctx, ref, RequesterOpen{OwnerType: "property.unit", OwnerID: "nope", Title: "SYNTH x"})
	wantCode(t, "owner that does not exist", err, phiguard.ErrInvalid)

	if _, err := f.svc.Assign(ctx, admin, em.ID, Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, desk, em.ID, "SYNTH plumber on the way", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, desk, em.ID, "SYNTH internal", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CommentFor(ctx, ref, em.ID, "SYNTH thank you"); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ListFor(ctx, ref, "")
	if err != nil || len(list) != 2 {
		t.Fatalf("list for %+v %v", list, err)
	}
	for _, x := range list {
		if x.AssigneeUserID != "" || x.CreatedBy != "" {
			t.Fatalf("requester sees staff ids %+v", x)
		}
	}
	cs, err := f.svc.SharedComments(ctx, ref, em.ID)
	if err != nil || len(cs) != 2 || cs[0].ByMe || !cs[1].ByMe {
		t.Fatalf("shared comments %+v %v", cs, err)
	}
	_, err = f.svc.ItemFor(ctx, other, em.ID)
	wantCode(t, "someone else's item", err, phiguard.ErrNotFound)
	_, err = f.svc.CommentFor(ctx, other, em.ID, "SYNTH hi")
	wantCode(t, "comment on someone else's item", err, phiguard.ErrNotFound)

	wantCode(t, "erase without a job name", f.svc.EraseRequester(ctx, authz.SystemJob{}, synthTenant, ref.Requester), phiguard.ErrInvalid)
	wantCode(t, "erase", f.svc.EraseRequester(ctx, authz.SystemJob{Name: "property"}, synthTenant, ref.Requester), "")
	if list, _ = f.svc.ListFor(ctx, ref, ""); len(list) != 0 {
		t.Fatalf("erased requester still has items %+v", list)
	}
	all, _ := f.store.ListComments(ctx, synthTenant, em.ID, false)
	erased := 0
	for _, c := range all {
		if c.ErasedAt != nil && c.Body == tasks.ErasedBody {
			erased++
		}
	}
	if erased != 1 {
		t.Fatalf("erased %d comments", erased)
	}
	ev := chain(t, f.log, synthTenant)
	var sources = map[string]bool{}
	for _, e := range ev {
		sources[e.Source] = true
		if e.Source == requesterSource && e.ActorUserID != "" {
			t.Errorf("requester event names a user: %+v", e)
		}
	}
	if !sources[requesterSource] || !sources["system:property"] {
		t.Errorf("sources %v", sources)
	}
}

func TestRegistry(t *testing.T) {
	reg := tasks.NewRegistry()
	ok := func(context.Context, authz.Actor, string) error { return nil }
	ex := func(context.Context, string, string) error { return nil }
	good := tasks.Owner{Type: "customer", Class: phiguard.P1, Exists: ex, MayRead: ok, MayWrite: ok, Categories: []string{"follow_up"}}
	if err := reg.AddOwner(good); err != nil {
		t.Fatal(err)
	}
	if err := reg.AddOwner(good); !errors.Is(err, tasks.ErrDuplicateOwner) {
		t.Fatalf("duplicate %v", err)
	}
	for _, bad := range []tasks.Owner{
		{Type: "Bad Type", Class: phiguard.P1, Exists: ex, MayRead: ok, MayWrite: ok},
		{Type: "notes", Class: phiguard.P3, Exists: ex, MayRead: ok, MayWrite: ok},
		{Type: "x", Class: phiguard.P1, MayRead: ok, MayWrite: ok},
		{Type: "y", Class: phiguard.P1, Exists: ex, MayRead: ok, MayWrite: ok, Categories: []string{"a", "a"}},
		{Type: "z", Label: "bad\x00label", Class: phiguard.P1, Exists: ex, MayRead: ok, MayWrite: ok},
	} {
		if err := reg.AddOwner(bad); !errors.Is(err, tasks.ErrBadOwner) {
			t.Errorf("bad owner %q accepted: %v", bad.Type, err)
		}
	}
	reg.Freeze()
	good.Type = "later"
	if err := reg.AddOwner(good); !errors.Is(err, tasks.ErrFrozen) {
		t.Fatalf("frozen %v", err)
	}
	if got := reg.Categories(); len(got) != 1 || got[0] != "follow_up" {
		t.Fatalf("categories %v", got)
	}
}

// Staff learn the owner types (labels, categories), never their rules; a
// field role is refused.
func TestOwnerTypes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.svc.OwnerTypes(ctx, desk)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Type != "office" || got[0].Label != "office" || got[1].Label != "Unit work" ||
		!got[1].Approval || len(got[1].Categories) != 2 {
		t.Fatalf("owner types %+v", got)
	}
	got[1].Categories[0] = "changed"
	if again, _ := f.svc.OwnerTypes(ctx, admin); again[1].Categories[0] != "plumbing" {
		t.Fatal("a caller changed the registry")
	}
	if _, err := f.svc.OwnerTypes(ctx, tech); err == nil {
		t.Fatal("a field role read the owner types")
	}
}
