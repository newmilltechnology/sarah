//go:build !assembly || m_tasks

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeWorkItem    = "6c6c6c6c-0000-4000-8000-0000000000b1"
	fakeWorkVendor  = "6c6c6c6c-0000-4000-8000-0000000000b2"
	fakeWorkVendorU = "6c6c6c6c-0000-4000-8000-0000000000b3"
)

// tasksFake is the window's fake server with the tasks routes on.
type tasksFake struct {
	*fakeAPI
	off     bool
	owners  []coreclient.TaskOwner
	status  string
	members []string
	moved   coreclient.TaskMove
	mine    []coreclient.TaskAssigned
}

func newTasksFake(role string) *tasksFake {
	return &tasksFake{fakeAPI: &fakeAPI{role: role}, status: "pending",
		owners: []coreclient.TaskOwner{
			{Type: "property.unit", Label: "Unit work", Categories: []string{"plumbing", "electrical"}, Approval: true},
			{Type: "office", Label: "Office", Categories: []string{}},
		},
		mine: []coreclient.TaskAssigned{
			{ID: "m-done", Title: "SYNTH Old job", Status: "done", CreatedAt: time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)},
			{ID: fakeWorkItem, Title: "SYNTH <Leak>", Status: "open", Category: "plumbing", PlaceLabel: "SYNTH 1A",
				Street: "1 Example Way", City: "Testville", CreatedAt: time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC)},
		}}
}

var errOff = &coreclient.APIError{Status: 404, Code: "not_found"}

func (f *tasksFake) Staff(ctx context.Context) ([]coreclient.Staff, error) {
	list, _ := f.fakeAPI.Staff(ctx)
	return append(list, coreclient.Staff{ID: fakeWorkVendorU, DisplayName: "SYNTH Vendor Sign-in", Role: "vendor"}), nil
}

func (f *tasksFake) item() coreclient.TaskItem {
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	return coreclient.TaskItem{ID: fakeWorkItem, OwnerType: "property.unit", OwnerID: "u1", Category: "plumbing", Title: "SYNTH <Leak>",
		Details: "SYNTH <b>drip</b>", Priority: "normal", Status: f.status, DueAt: &at, AssigneeVendorID: fakeWorkVendor,
		RequesterKind: "customer", RequesterID: fakeClient, CreatedAt: at, UpdatedAt: at}
}

func (f *tasksFake) TaskOwners(ctx context.Context) ([]coreclient.TaskOwner, error) {
	if f.off {
		return nil, errOff
	}
	return f.owners, nil
}
func (f *tasksFake) TaskItems(ctx context.Context, ownerType string, openOnly bool) ([]coreclient.TaskItem, error) {
	f.log("items:" + ownerType + ":" + map[bool]string{true: "open", false: "all"}[openOnly])
	if ownerType != "property.unit" {
		return nil, nil
	}
	return []coreclient.TaskItem{f.item()}, nil
}
func (f *tasksFake) TaskItem(ctx context.Context, id string) (coreclient.TaskItem, error) {
	if id != fakeWorkItem {
		return coreclient.TaskItem{}, errOff
	}
	return f.item(), nil
}
func (f *tasksFake) MoveTask(ctx context.Context, id string, m coreclient.TaskMove) (coreclient.TaskItem, error) {
	f.moved = m
	f.log("move:" + id + ":" + m.To)
	return f.item(), nil
}
func (f *tasksFake) ApproveTask(ctx context.Context, id, userID, vendorID string) (coreclient.TaskItem, error) {
	f.log("approve:" + id + ":" + userID + ":" + vendorID)
	return f.item(), nil
}
func (f *tasksFake) AssignTask(ctx context.Context, id, userID, vendorID string) (coreclient.TaskItem, error) {
	f.log("assign:" + id + ":" + userID + ":" + vendorID)
	return f.item(), nil
}
func (f *tasksFake) DeclineTask(ctx context.Context, id, reason string) (coreclient.TaskItem, error) {
	f.log("decline:" + id + ":" + reason)
	return f.item(), nil
}
func (f *tasksFake) TaskComments(ctx context.Context, id string) ([]coreclient.TaskComment, error) {
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	return []coreclient.TaskComment{
		{ID: "c1", ByRequester: true, Body: "SYNTH <i>still</i> dripping", Shared: true, CreatedAt: at},
		{ID: "c2", AuthorUserID: fakeAdmin, Body: "SYNTH On it", CreatedAt: at.Add(time.Hour)},
	}, nil
}
func (f *tasksFake) AddTaskComment(ctx context.Context, id, body string, shared bool) error {
	f.log("comment:" + id + ":" + body + ":" + map[bool]string{true: "shared", false: "staff"}[shared])
	return nil
}
func (f *tasksFake) TaskVendors(ctx context.Context) ([]coreclient.TaskVendor, error) {
	if f.off {
		return nil, errOff
	}
	return []coreclient.TaskVendor{
		{ID: "6c6c6c6c-0000-4000-8000-0000000000b9", Name: "SYNTH Zed Old Co", Archived: true},
		{ID: fakeWorkVendor, Name: "SYNTH <Pipes> Ltd", Trade: "plumbing", Phone: "+15555550123"},
	}, nil
}
func (f *tasksFake) CreateTaskVendor(ctx context.Context, in coreclient.TaskVendorInput) (coreclient.TaskVendor, error) {
	f.log("vendor:" + in.Name + ":" + in.Trade + ":" + in.Phone)
	return coreclient.TaskVendor{ID: fakeWorkVendor, Name: in.Name}, nil
}
func (f *tasksFake) UpdateTaskVendor(ctx context.Context, id string, in coreclient.TaskVendorInput) (coreclient.TaskVendor, error) {
	f.log("vendorupdate:" + id + ":" + in.Name + ":" + map[bool]string{true: "archived", false: "active"}[in.Archived])
	return coreclient.TaskVendor{ID: id, Name: in.Name, Archived: in.Archived}, nil
}
func (f *tasksFake) TaskVendorMembers(ctx context.Context, vendorID string) ([]string, error) {
	return f.members, nil
}
func (f *tasksFake) AddTaskVendorMember(ctx context.Context, vendorID, userID string) error {
	f.log("member:" + vendorID + ":" + userID)
	return nil
}
func (f *tasksFake) RemoveTaskVendorMember(ctx context.Context, userID string) error {
	f.log("unlink:" + userID)
	return nil
}
func (f *tasksFake) MyTasks(ctx context.Context) ([]coreclient.TaskAssigned, error) {
	if f.off {
		return nil, errOff
	}
	return append([]coreclient.TaskAssigned(nil), f.mine...), nil
}
func (f *tasksFake) MyTask(ctx context.Context, id string) (coreclient.TaskAssigned, error) {
	for _, it := range f.mine {
		if it.ID == id {
			return it, nil
		}
	}
	return coreclient.TaskAssigned{}, errOff
}
func (f *tasksFake) MoveMyTask(ctx context.Context, id, to string) (coreclient.TaskAssigned, error) {
	f.log("mymove:" + id + ":" + to)
	return f.mine[1], nil
}
func (f *tasksFake) MyTaskComments(ctx context.Context, id string) ([]coreclient.TaskAssignedComment, error) {
	return []coreclient.TaskAssignedComment{{ID: "c9", ByMe: true, Body: "SYNTH Parts ordered", CreatedAt: time.Date(2026, 11, 22, 11, 0, 0, 0, time.UTC)}}, nil
}
func (f *tasksFake) CommentMyTask(ctx context.Context, id, body string) error {
	f.log("mycomment:" + id + ":" + body)
	return nil
}

func (f *tasksFake) called(s string) bool {
	for _, c := range f.calls {
		if c == s {
			return true
		}
	}
	return false
}

func signedInTasks(t *testing.T, role string) (*liveHandler, *tasksFake) {
	t.Helper()
	f := newTasksFake(role)
	h := newLiveHandler(f, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, f
}

// noContentIn fails when a redirect carries record content.
func noContentIn(t *testing.T, rec interface{ Header() http.Header }) {
	t.Helper()
	if strings.Contains(rec.Header().Get("Location"), "SYNTH") {
		t.Fatalf("content in the address: %q", rec.Header().Get("Location"))
	}
}

func TestWorkOff(t *testing.T) {
	h, f := signedInTasks(t, "admin")
	f.off = true
	for _, p := range []string{"/work", "/work/mine", "/work/vendors"} {
		if body := send(h, http.MethodGet, p, nil).Body.String(); !strings.Contains(body, "Work orders are off") {
			t.Errorf("%s: off not shown", p)
		}
	}
	hp, _ := signedIn(t, "admin")
	body := send(hp, http.MethodGet, "/work", nil).Body.String()
	if !strings.Contains(body, "Work orders are off") || !strings.Contains(body, `href="/work">Work`) {
		t.Fatal("a server without tasks not shown as off, or no nav link")
	}
	if strings.Contains(body, `class="badge"`) {
		t.Fatal("a badge without the module")
	}
}

func TestWorkList(t *testing.T) {
	h, f := signedInTasks(t, "front_desk")
	body := send(h, http.MethodGet, "/work", nil).Body.String()
	if !strings.Contains(body, "SYNTH &lt;Leak&gt;") || strings.Contains(body, "<Leak>") || !strings.Contains(body, "SYNTH &lt;Pipes&gt; Ltd") ||
		!strings.Contains(body, "Waiting for approval") || !f.called("items:property.unit:open") {
		t.Fatalf("list = %s", body)
	}
	// The nav shows the caller's unfinished work: one of two.
	if !strings.Contains(body, `<span class="badge">1</span>`) {
		t.Fatal("no count on the nav link")
	}
	send(h, http.MethodGet, "/work?owner=office&show=all", nil)
	if !f.called("items:office:all") {
		t.Fatal("owner and show not used")
	}
	send(h, http.MethodGet, "/work?owner=SYNTH-nope", nil)
	if f.calls[len(f.calls)-1] != "items:property.unit:open" {
		t.Fatalf("an unknown owner was asked: %v", f.calls)
	}
	f.owners = nil
	if body := send(h, http.MethodGet, "/work", nil).Body.String(); !strings.Contains(body, "Nothing in this build takes work items yet") {
		t.Fatal("no-owner text not shown")
	}
}

func TestWorkItemDecide(t *testing.T) {
	h, f := signedInTasks(t, "admin")
	rec := send(h, http.MethodGet, "/work/items/"+fakeWorkItem, nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Unit work, plumbing") || !strings.Contains(body, "SYNTH &lt;b&gt;drip&lt;/b&gt;") ||
		!strings.Contains(body, "Approve") || !strings.Contains(body, "Decline") || !strings.Contains(body, "<b>Requester</b>") ||
		!strings.Contains(body, "<b>You</b>") || !strings.Contains(body, "The requester may read it") ||
		strings.Contains(body, "SYNTH Zed Old Co") || strings.Contains(body, "SYNTH Vendor Sign-in") {
		t.Fatalf("item = %d %s", rec.Code, body)
	}
	rec = send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/approve", url.Values{"assignee": {"v:" + fakeWorkVendor}})
	if rec.Header().Get("Location") != "/work/items/"+fakeWorkItem+"?notice=approved" || !f.called("approve:"+fakeWorkItem+"::"+fakeWorkVendor) {
		t.Fatalf("approve = %q %v", rec.Header().Get("Location"), f.calls)
	}
	n := len(f.calls)
	if rec := send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/approve", url.Values{"assignee": {"x:1"}}); rec.Code != 200 || len(f.calls) != n {
		t.Fatal("a bad assignee was sent")
	}
	if rec := send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/decline", url.Values{"reason": {"  "}}); rec.Code != 200 || len(f.calls) != n {
		t.Fatal("an empty reason was sent")
	}
	rec = send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/decline", url.Values{"reason": {"SYNTH Not ours"}})
	if !f.called("decline:"+fakeWorkItem+":SYNTH Not ours") || rec.Header().Get("Location") != "/work/items/"+fakeWorkItem+"?notice=declined" {
		t.Fatal("decline not sent")
	}
	noContentIn(t, rec)
	rec = send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/comment", url.Values{"body": {"SYNTH Booked"}, "shared": {"1"}})
	if !f.called("comment:"+fakeWorkItem+":SYNTH Booked:shared") || rec.Header().Get("Location") != "/work/items/"+fakeWorkItem+"?notice=comment" {
		t.Fatal("comment not sent")
	}
	if rec := send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/nope", url.Values{}); rec.Code != 404 {
		t.Fatalf("unknown action = %d", rec.Code)
	}
	if body := send(h, http.MethodGet, "/work/items/6c6c6c6c-0000-4000-8000-0000000000ff", nil).Body.String(); !strings.Contains(body, "Not found") {
		t.Fatal("unknown item not reported")
	}
}

func TestWorkItemMoveAndAssign(t *testing.T) {
	h, f := signedInTasks(t, "admin")
	f.status = "open"
	body := send(h, http.MethodGet, "/work/items/"+fakeWorkItem, nil).Body.String()
	if strings.Contains(body, ">Approve<") || !strings.Contains(body, `value="v:`+fakeWorkVendor+`" selected`) || !strings.Contains(body, ">In progress<") {
		t.Fatalf("open item = %s", body)
	}
	n := len(f.calls)
	if rec := send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/move", url.Values{"to": {"scheduled"}, "date": {""}}); rec.Code != 200 || len(f.calls) != n {
		t.Fatal("scheduling without a time was sent")
	}
	rec := send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/move", url.Values{"to": {"scheduled"}, "date": {"2026-11-24"}, "time": {"10:30"}})
	if !f.called("move:"+fakeWorkItem+":scheduled") || f.moved.ScheduledFor == nil ||
		!f.moved.ScheduledFor.Equal(time.Date(2026, 11, 24, 10, 30, 0, 0, time.UTC)) || rec.Header().Get("Location") != "/work/items/"+fakeWorkItem+"?notice=moved" {
		t.Fatalf("move = %+v", f.moved)
	}
	send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/move", url.Values{"to": {"done"}})
	if f.moved.To != "done" || f.moved.ScheduledFor != nil {
		t.Fatal("done carried a time")
	}
	send(h, http.MethodPost, "/work/items/"+fakeWorkItem+"/assign", url.Values{"assignee": {"u:" + fakeClinician}})
	if !f.called("assign:" + fakeWorkItem + ":" + fakeClinician + ":") {
		t.Fatal("assign not sent")
	}
	// Front desk moves work but sees none of the administrator's forms.
	hd, _ := signedInTasks(t, "front_desk")
	body = send(hd, http.MethodGet, "/work/items/"+fakeWorkItem, nil).Body.String()
	if strings.Contains(body, ">Assign<") || strings.Contains(body, ">Approve<") || !strings.Contains(body, ">Save<") {
		t.Fatal("front desk sees admin forms, or no move form")
	}
}

func TestMyWork(t *testing.T) {
	h, f := signedInTasks(t, "front_desk")
	body := send(h, http.MethodGet, "/work/mine", nil).Body.String()
	leak, old := strings.Index(body, "SYNTH &lt;Leak&gt;"), strings.Index(body, "SYNTH Old job")
	if leak < 0 || old < 0 || leak > old {
		t.Fatalf("unfinished work not first: %s", body)
	}
	body = send(h, http.MethodGet, "/work/mine/"+fakeWorkItem, nil).Body.String()
	if !strings.Contains(body, "1 Example Way") || !strings.Contains(body, ">Start<") || !strings.Contains(body, ">Done<") || !strings.Contains(body, "<b>You</b>") {
		t.Fatalf("my item = %s", body)
	}
	rec := send(h, http.MethodPost, "/work/mine/"+fakeWorkItem+"/start", url.Values{})
	if !f.called("mymove:"+fakeWorkItem+":in_progress") || rec.Header().Get("Location") != "/work/mine/"+fakeWorkItem+"?notice=moved" {
		t.Fatal("start not sent")
	}
	send(h, http.MethodPost, "/work/mine/"+fakeWorkItem+"/finish", url.Values{})
	if !f.called("mymove:" + fakeWorkItem + ":done") {
		t.Fatal("finish not sent")
	}
	rec = send(h, http.MethodPost, "/work/mine/"+fakeWorkItem+"/comment", url.Values{"body": {""}})
	if rec.Code != 200 || f.called("mycomment:"+fakeWorkItem+":") {
		t.Fatal("an empty comment was sent")
	}
	send(h, http.MethodPost, "/work/mine/"+fakeWorkItem+"/comment", url.Values{"body": {"SYNTH Fixed"}})
	if !f.called("mycomment:" + fakeWorkItem + ":SYNTH Fixed") {
		t.Fatal("comment not sent")
	}
	if body := send(h, http.MethodGet, "/work/mine/m-done", nil).Body.String(); strings.Contains(body, "/start\"") || strings.Contains(body, "/finish\"") {
		t.Fatal("finished work offers moves")
	}
}

func TestWorkVendors(t *testing.T) {
	h, f := signedInTasks(t, "admin")
	body := send(h, http.MethodGet, "/work/vendors", nil).Body.String()
	pipes, zed := strings.Index(body, "SYNTH &lt;Pipes&gt; Ltd"), strings.Index(body, "SYNTH Zed Old Co")
	if pipes < 0 || zed < 0 || pipes > zed || !strings.Contains(body, `<option value="electrical"`) || !strings.Contains(body, "Add a vendor") {
		t.Fatalf("vendors = %s", body)
	}
	rec := send(h, http.MethodPost, "/work/vendors", url.Values{"name": {"SYNTH Sparks"}, "phone": {"555-0123"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "country code") || !strings.Contains(rec.Body.String(), `value="SYNTH Sparks"`) {
		t.Fatal("bad phone not refused with the form kept")
	}
	rec = send(h, http.MethodPost, "/work/vendors", url.Values{"name": {" SYNTH Sparks "}, "trade": {"electrical"}, "phone": {"+15555550199"}})
	if !f.called("vendor:SYNTH Sparks:electrical:+15555550199") || rec.Header().Get("Location") != "/work/vendors/"+fakeWorkVendor+"?notice=vendor" {
		t.Fatalf("create = %q %v", rec.Header().Get("Location"), f.calls)
	}
	noContentIn(t, rec)
	body = send(h, http.MethodGet, "/work/vendors/"+fakeWorkVendor, nil).Body.String()
	if !strings.Contains(body, "SYNTH Vendor Sign-in") || strings.Contains(body, ">Unlink<") {
		t.Fatalf("vendor page = %s", body)
	}
	send(h, http.MethodPost, "/work/vendors/"+fakeWorkVendor+"/members", url.Values{"user_id": {fakeWorkVendorU}})
	if !f.called("member:" + fakeWorkVendor + ":" + fakeWorkVendorU) {
		t.Fatal("link not sent")
	}
	f.members = []string{fakeWorkVendorU}
	body = send(h, http.MethodGet, "/work/vendors/"+fakeWorkVendor, nil).Body.String()
	if !strings.Contains(body, ">Unlink<") || strings.Contains(body, "Pick a vendor sign-in") {
		t.Fatal("linked sign-in not shown")
	}
	send(h, http.MethodPost, "/work/vendors/"+fakeWorkVendor+"/members/"+fakeWorkVendorU+"/remove", url.Values{})
	if !f.called("unlink:" + fakeWorkVendorU) {
		t.Fatal("unlink not sent")
	}
	send(h, http.MethodPost, "/work/vendors/"+fakeWorkVendor, url.Values{"name": {"SYNTH Pipes"}, "archived": {"1"}})
	if !f.called("vendorupdate:" + fakeWorkVendor + ":SYNTH Pipes:archived") {
		t.Fatal("archive not sent")
	}
	// Front desk reads vendors and changes none.
	hd, _ := signedInTasks(t, "front_desk")
	body = send(hd, http.MethodGet, "/work/vendors/"+fakeWorkVendor, nil).Body.String()
	if strings.Contains(body, `action="/work/vendors/`+fakeWorkVendor) || !strings.Contains(body, "15555550123") {
		t.Fatalf("front desk sees the edit form, or no details: %s", body)
	}
	if body := send(hd, http.MethodGet, "/work/vendors", nil).Body.String(); strings.Contains(body, "Add a vendor") {
		t.Fatal("front desk offered to add a vendor")
	}
}

func TestWorkNotFound(t *testing.T) {
	h, _ := signedInTasks(t, "admin")
	for _, p := range []string{"/work/x", "/work/items", "/work/vendors/a/b"} {
		if rec := send(h, http.MethodGet, p, nil); rec.Code != 404 {
			t.Errorf("%s = %d", p, rec.Code)
		}
	}
}
