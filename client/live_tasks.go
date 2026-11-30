//go:build !assembly || m_tasks

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// The Work pages: work items (tasks and work orders) on the records the
// build's modules register, the approved vendors, and the caller's own
// work. They ask the server's tasks routes, which answer 404 when the
// server does not carry the tasks module; the pages then say so. The
// server decides who may read, move, decide and assign; the pages offer
// what the role may try and show what the server answers. Titles, details
// and comments are shown and kept nowhere: not in the address, a cookie or
// a file.

// tasksAPI is what the Work pages ask of the server. *coreclient.Client
// implements it; tests use a fake.
type tasksAPI interface {
	TaskOwners(ctx context.Context) ([]coreclient.TaskOwner, error)
	TaskItems(ctx context.Context, ownerType string, openOnly bool) ([]coreclient.TaskItem, error)
	TaskItem(ctx context.Context, id string) (coreclient.TaskItem, error)
	MoveTask(ctx context.Context, id string, m coreclient.TaskMove) (coreclient.TaskItem, error)
	ApproveTask(ctx context.Context, id, userID, vendorID string) (coreclient.TaskItem, error)
	AssignTask(ctx context.Context, id, userID, vendorID string) (coreclient.TaskItem, error)
	DeclineTask(ctx context.Context, id, reason string) (coreclient.TaskItem, error)
	TaskComments(ctx context.Context, id string) ([]coreclient.TaskComment, error)
	AddTaskComment(ctx context.Context, id, body string, shared bool) error
	TaskVendors(ctx context.Context) ([]coreclient.TaskVendor, error)
	CreateTaskVendor(ctx context.Context, in coreclient.TaskVendorInput) (coreclient.TaskVendor, error)
	UpdateTaskVendor(ctx context.Context, id string, in coreclient.TaskVendorInput) (coreclient.TaskVendor, error)
	TaskVendorMembers(ctx context.Context, vendorID string) ([]string, error)
	AddTaskVendorMember(ctx context.Context, vendorID, userID string) error
	RemoveTaskVendorMember(ctx context.Context, userID string) error
	MyTasks(ctx context.Context) ([]coreclient.TaskAssigned, error)
	MyTask(ctx context.Context, id string) (coreclient.TaskAssigned, error)
	MoveMyTask(ctx context.Context, id, to string) (coreclient.TaskAssigned, error)
	MyTaskComments(ctx context.Context, id string) ([]coreclient.TaskAssignedComment, error)
	CommentMyTask(ctx context.Context, id, body string) error
}

var _ tasksAPI = (*coreclient.Client)(nil)

// tasksOff is the pages' text when the server does not carry the module.
const tasksOff = "Work orders are off on this server."

// Notices chosen by a code in the address, never by text from it.
var tasksNotices = map[string]string{
	"moved":    "Saved.",
	"approved": "Approved.",
	"declined": "Declined. The requester sees the reason.",
	"assigned": "Assigned.",
	"comment":  "Comment added.",
	"vendor":   "Vendor saved.",
	"member":   "Sign-in linked to the vendor.",
	"removed":  "Sign-in unlinked.",
	"failed":   "The server could not do that.",
}

// Limits the pages check before asking the server, which checks them again.
const (
	taskMaxComment = 2000
	taskMaxReason  = 500
	taskMaxVendor  = 120
)

// Status words and the pill each status wears.
var taskStatusWords = map[string]string{
	"pending": "Waiting for approval", "open": "Open", "scheduled": "Scheduled", "in_progress": "In progress",
	"done": "Done", "declined": "Declined", "cancelled": "Cancelled",
}

var taskStatusPill = map[string]string{
	"pending": "pending", "open": "active", "scheduled": "confirmed", "in_progress": "booked",
	"done": "attended", "declined": "cancelled", "cancelled": "cancelled",
}

// taskMoves is where staff may move an item from each status (the server's
// flow; approve and decline are the administrator's own buttons).
var taskMoves = map[string][]string{
	"pending":     {"cancelled"},
	"open":        {"scheduled", "in_progress", "done", "cancelled"},
	"scheduled":   {"scheduled", "open", "in_progress", "done", "cancelled"},
	"in_progress": {"scheduled", "done"},
}

func taskFinal(s string) bool { return s == "done" || s == "declined" || s == "cancelled" }

func taskWord(s string) string {
	if w, ok := taskStatusWords[s]; ok {
		return w
	}
	return s
}

func (h *liveHandler) tasksAPI() (tasksAPI, bool) {
	t, ok := h.api.(tasksAPI)
	return t, ok
}

// tasksOffErr reports whether err means the server does not carry the
// module.
func tasksOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

func (h *liveHandler) tasksMessage(w http.ResponseWriter, r *http.Request, errMsg string) {
	_, me := h.state()
	h.render(w, r, "message", pageView{Title: "Work", Me: me, Nav: "work", Error: errMsg})
}

// tasksRoutes serves everything under /work.
func (h *liveHandler) tasksRoutes(w http.ResponseWriter, r *http.Request) {
	t, ok := h.tasksAPI()
	if !ok {
		h.tasksMessage(w, r, tasksOff)
		return
	}
	post := r.Method == http.MethodPost
	q := r.URL.Query()
	notice, errMsg := tasksNotices[q.Get("notice")], tasksNotices[q.Get("error")]
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/work"), "/"), "/")
	if len(parts) == 1 && parts[0] == "" {
		parts = nil
	}
	switch {
	case len(parts) == 0 && !post:
		h.workPage(w, r, t, q.Get("owner"), q.Get("show"), notice)
	case len(parts) == 2 && parts[0] == "items" && !post:
		h.workItemPage(w, r, t, parts[1], notice, errMsg, "")
	case len(parts) == 3 && parts[0] == "items" && post:
		h.workItemPost(w, r, t, parts[1], parts[2])
	case len(parts) == 1 && parts[0] == "mine" && !post:
		h.myWorkPage(w, r, t, notice)
	case len(parts) == 2 && parts[0] == "mine" && !post:
		h.myWorkItemPage(w, r, t, parts[1], notice, errMsg, "")
	case len(parts) == 3 && parts[0] == "mine" && post:
		h.myWorkPost(w, r, t, parts[1], parts[2])
	case len(parts) == 1 && parts[0] == "vendors" && !post:
		h.vendorsPage(w, r, t, notice, "", coreclient.TaskVendorInput{})
	case len(parts) == 1 && parts[0] == "vendors" && post:
		h.vendorCreate(w, r, t)
	case len(parts) == 2 && parts[0] == "vendors" && !post:
		h.vendorPage(w, r, t, parts[1], notice, errMsg, nil)
	case len(parts) == 2 && parts[0] == "vendors" && post:
		h.vendorUpdate(w, r, t, parts[1])
	case len(parts) == 3 && parts[0] == "vendors" && parts[2] == "members" && post:
		h.vendorMemberAdd(w, r, t, parts[1])
	case len(parts) == 5 && parts[0] == "vendors" && parts[2] == "members" && parts[4] == "remove" && post:
		h.vendorMemberRemove(w, r, t, parts[1], parts[3])
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// taskPeople is who an item may be assigned to, and the names the pages
// show for ids: staff by display name, vendors by name.
type taskPeople struct {
	Staff   []coreclient.Staff // staff who may be assigned (not vendor sign-ins)
	Vendors []coreclient.TaskVendor
	names   map[string]string
}

func (h *liveHandler) taskPeople(ctx context.Context, t tasksAPI) taskPeople {
	p := taskPeople{names: map[string]string{}}
	if list, err := h.api.Staff(ctx); err == nil {
		for _, s := range list {
			p.names["u:"+s.ID] = s.DisplayName
			if s.Role != "vendor" {
				p.Staff = append(p.Staff, s)
			}
		}
	}
	if vs, err := t.TaskVendors(ctx); err == nil {
		for _, v := range vs {
			p.names["v:"+v.ID] = v.Name
			if !v.Archived {
				p.Vendors = append(p.Vendors, v)
			}
		}
	}
	return p
}

func (p taskPeople) assignee(userID, vendorID string) string {
	switch {
	case userID != "":
		if n := p.names["u:"+userID]; n != "" {
			return n
		}
		return "Staff"
	case vendorID != "":
		if n := p.names["v:"+vendorID]; n != "" {
			return n
		}
		return "Vendor"
	}
	return ""
}

// parseAssignee reads the assignee select: "u:<id>", "v:<id>" or "" for
// no one.
func parseAssignee(v string) (userID, vendorID string, ok bool) {
	kind, id, _ := strings.Cut(v, ":")
	switch {
	case v == "":
		return "", "", true
	case kind == "u" && id != "":
		return id, "", true
	case kind == "v" && id != "":
		return "", id, true
	}
	return "", "", false
}

// --- the work list.

type workRow struct {
	coreclient.TaskItem
	Word, Pill, Assignee string
}

type workView struct {
	Off    bool
	Owners []coreclient.TaskOwner
	Owner  coreclient.TaskOwner
	Show   string // open or all
	Rows   []workRow
}

func (h *liveHandler) workPage(w http.ResponseWriter, r *http.Request, t tasksAPI, owner, show, notice string) {
	ctx := r.Context()
	_, me := h.state()
	if show != "all" {
		show = "open"
	}
	v := workView{Show: show}
	page := pageView{Title: "Work", Me: me, Nav: "work", Notice: notice, Data: &v}
	owners, err := t.TaskOwners(ctx)
	if err != nil {
		if tasksOffErr(err) {
			v.Off = true
			h.render(w, r, "work", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	v.Owners = owners
	if len(owners) == 0 {
		h.render(w, r, "work", page)
		return
	}
	v.Owner = owners[0]
	for _, o := range owners {
		if o.Type == owner {
			v.Owner = o
		}
	}
	items, err := t.TaskItems(ctx, v.Owner.Type, show == "open")
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = friendly(err)
		h.render(w, r, "work", page)
		return
	}
	people := h.taskPeople(ctx, t)
	for _, it := range items {
		v.Rows = append(v.Rows, workRow{TaskItem: it, Word: taskWord(it.Status), Pill: taskStatusPill[it.Status],
			Assignee: people.assignee(it.AssigneeUserID, it.AssigneeVendorID)})
	}
	h.render(w, r, "work", page)
}

// --- one item.

type taskCommentRow struct {
	coreclient.TaskComment
	Who string
}

type moveOption struct{ Value, Word string }

type workItemView struct {
	Item       coreclient.TaskItem
	OwnerLabel string
	Word, Pill string
	Assignee   string
	Moves      []moveOption
	Admin      bool
	People     taskPeople
	Current    string // the assignee select's current value
	Comments   []taskCommentRow
	Draft      string
	Today      string
}

func (h *liveHandler) workItemPage(w http.ResponseWriter, r *http.Request, t tasksAPI, id, notice, errMsg, draft string) {
	ctx := r.Context()
	_, me := h.state()
	it, err := t.TaskItem(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.tasksMessage(w, r, friendly(err))
		return
	}
	comments, err := t.TaskComments(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		errMsg = friendly(err)
	}
	people := h.taskPeople(ctx, t)
	v := workItemView{Item: it, OwnerLabel: it.OwnerType, Word: taskWord(it.Status), Pill: taskStatusPill[it.Status],
		Assignee: people.assignee(it.AssigneeUserID, it.AssigneeVendorID), Admin: me.Role == "admin", People: people,
		Draft: draft, Today: h.clock().In(h.loc).Format("2006-01-02")}
	if owners, err := t.TaskOwners(ctx); err == nil {
		for _, o := range owners {
			if o.Type == it.OwnerType {
				v.OwnerLabel = o.Label
			}
		}
	}
	switch {
	case it.AssigneeUserID != "":
		v.Current = "u:" + it.AssigneeUserID
	case it.AssigneeVendorID != "":
		v.Current = "v:" + it.AssigneeVendorID
	}
	for _, to := range taskMoves[it.Status] {
		word := taskWord(to)
		if to == it.Status {
			word = "Reschedule"
		}
		v.Moves = append(v.Moves, moveOption{Value: to, Word: word})
	}
	for _, c := range comments {
		row := taskCommentRow{TaskComment: c}
		switch {
		case c.ByRequester:
			row.Who = "Requester"
		case c.AuthorUserID == me.UserID:
			row.Who = "You"
		default:
			row.Who = people.assignee(c.AuthorUserID, "")
		}
		v.Comments = append(v.Comments, row)
	}
	h.render(w, r, "work_item", pageView{Title: "Work", Me: me, Nav: "work", Notice: notice, Error: errMsg, Data: &v})
}

// workItemPost answers the item's forms: move, approve, decline, assign,
// comment.
func (h *liveHandler) workItemPost(w http.ResponseWriter, r *http.Request, t tasksAPI, id, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	back := "/work/items/" + url.PathEscape(id)
	var err error
	notice := ""
	switch action {
	case "move":
		m := coreclient.TaskMove{To: r.FormValue("to")}
		if _, ok := taskStatusWords[m.To]; !ok {
			h.workItemPage(w, r, t, id, "", "Pick what happens next.", "")
			return
		}
		if m.To == "scheduled" {
			at, perr := time.ParseInLocation("2006-01-02 15:04", r.FormValue("date")+" "+r.FormValue("time"), h.loc)
			if perr != nil {
				h.workItemPage(w, r, t, id, "", "Give a day and time to schedule it for.", "")
				return
			}
			m.ScheduledFor = &at
		}
		_, err = t.MoveTask(ctx, id, m)
		notice = "moved"
	case "approve", "assign":
		userID, vendorID, ok := parseAssignee(r.FormValue("assignee"))
		if !ok {
			h.workItemPage(w, r, t, id, "", "Pick who does the work.", "")
			return
		}
		if action == "approve" {
			_, err = t.ApproveTask(ctx, id, userID, vendorID)
			notice = "approved"
		} else {
			_, err = t.AssignTask(ctx, id, userID, vendorID)
			notice = "assigned"
		}
	case "decline":
		reason, ok := checkText(r.FormValue("reason"), taskMaxReason)
		if !ok {
			h.workItemPage(w, r, t, id, "", "Give a reason, up to 500 characters. The requester sees it.", "")
			return
		}
		_, err = t.DeclineTask(ctx, id, reason)
		notice = "declined"
	case "comment":
		raw := r.FormValue("body")
		body, ok := checkText(raw, taskMaxComment)
		if !ok {
			h.workItemPage(w, r, t, id, "", "Write a comment of up to 2,000 characters.", raw)
			return
		}
		if err = t.AddTaskComment(ctx, id, body, r.FormValue("shared") == "1"); err != nil {
			if h.signedOutOn(err) {
				h.fail(w, r, err)
				return
			}
			h.workItemPage(w, r, t, id, "", friendly(err), raw)
			return
		}
		notice = "comment"
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.workItemPage(w, r, t, id, "", friendly(err), "")
		return
	}
	redirect(w, back+"?notice="+notice)
}

// --- my work.

type myWorkRow struct {
	coreclient.TaskAssigned
	Word, Pill string
}

type myWorkView struct {
	Off  bool
	Rows []myWorkRow
}

func (h *liveHandler) myWorkPage(w http.ResponseWriter, r *http.Request, t tasksAPI, notice string) {
	_, me := h.state()
	v := myWorkView{}
	page := pageView{Title: "My work", Me: me, Nav: "work", Notice: notice, Data: &v}
	items, err := t.MyTasks(r.Context())
	if err != nil {
		if tasksOffErr(err) {
			v.Off = true
			h.render(w, r, "my_work", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	// Unfinished work first, then by when it was asked for, newest first.
	sort.SliceStable(items, func(i, j int) bool {
		fi, fj := taskFinal(items[i].Status), taskFinal(items[j].Status)
		if fi != fj {
			return !fi
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	for _, it := range items {
		v.Rows = append(v.Rows, myWorkRow{TaskAssigned: it, Word: taskWord(it.Status), Pill: taskStatusPill[it.Status]})
	}
	h.render(w, r, "my_work", page)
}

type myCommentRow struct {
	coreclient.TaskAssignedComment
	Who string
}

type myWorkItemView struct {
	Item       coreclient.TaskAssigned
	Word, Pill string
	CanStart   bool
	CanFinish  bool
	Comments   []myCommentRow
	Draft      string
}

func (h *liveHandler) myWorkItemPage(w http.ResponseWriter, r *http.Request, t tasksAPI, id, notice, errMsg, draft string) {
	ctx := r.Context()
	_, me := h.state()
	it, err := t.MyTask(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.tasksMessage(w, r, friendly(err))
		return
	}
	comments, err := t.MyTaskComments(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		errMsg = friendly(err)
	}
	v := myWorkItemView{Item: it, Word: taskWord(it.Status), Pill: taskStatusPill[it.Status], Draft: draft,
		CanStart: it.Status == "open" || it.Status == "scheduled", CanFinish: !taskFinal(it.Status) && it.Status != "pending"}
	for _, c := range comments {
		row := myCommentRow{TaskAssignedComment: c, Who: "Staff"}
		switch {
		case c.ByMe:
			row.Who = "You"
		case c.ByRequester:
			row.Who = "Requester"
		}
		v.Comments = append(v.Comments, row)
	}
	h.render(w, r, "my_work_item", pageView{Title: "My work", Me: me, Nav: "work", Notice: notice, Error: errMsg, Data: &v})
}

func (h *liveHandler) myWorkPost(w http.ResponseWriter, r *http.Request, t tasksAPI, id, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	var err error
	notice := ""
	switch action {
	case "start", "finish":
		to := "in_progress"
		if action == "finish" {
			to = "done"
		}
		_, err = t.MoveMyTask(ctx, id, to)
		notice = "moved"
	case "comment":
		raw := r.FormValue("body")
		body, ok := checkText(raw, taskMaxComment)
		if !ok {
			h.myWorkItemPage(w, r, t, id, "", "Write a comment of up to 2,000 characters.", raw)
			return
		}
		if err = t.CommentMyTask(ctx, id, body); err != nil {
			if h.signedOutOn(err) {
				h.fail(w, r, err)
				return
			}
			h.myWorkItemPage(w, r, t, id, "", friendly(err), raw)
			return
		}
		notice = "comment"
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.myWorkItemPage(w, r, t, id, "", friendly(err), "")
		return
	}
	redirect(w, "/work/mine/"+url.PathEscape(id)+"?notice="+notice)
}

// --- vendors.

type vendorsView struct {
	Off     bool
	Admin   bool
	Vendors []coreclient.TaskVendor
	Trades  []string
	Form    coreclient.TaskVendorInput
}

// taskTrades is every category the build's owners use: a vendor's trade is
// one of them.
func taskTrades(ctx context.Context, t tasksAPI) []string {
	owners, err := t.TaskOwners(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, o := range owners {
		for _, c := range o.Categories {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (h *liveHandler) vendorsPage(w http.ResponseWriter, r *http.Request, t tasksAPI, notice, errMsg string, form coreclient.TaskVendorInput) {
	ctx := r.Context()
	_, me := h.state()
	v := vendorsView{Admin: me.Role == "admin", Form: form}
	page := pageView{Title: "Vendors", Me: me, Nav: "work", Notice: notice, Error: errMsg, Data: &v}
	vs, err := t.TaskVendors(ctx)
	if err != nil {
		if tasksOffErr(err) {
			v.Off = true
			h.render(w, r, "work_vendors", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	sort.SliceStable(vs, func(i, j int) bool {
		if vs[i].Archived != vs[j].Archived {
			return !vs[i].Archived
		}
		return strings.ToLower(vs[i].Name) < strings.ToLower(vs[j].Name)
	})
	v.Vendors, v.Trades = vs, taskTrades(ctx, t)
	h.render(w, r, "work_vendors", page)
}

// vendorForm reads and checks the vendor form; the message is empty when
// it is fit to send.
func vendorForm(r *http.Request) (coreclient.TaskVendorInput, string) {
	in := coreclient.TaskVendorInput{Name: r.FormValue("name"), Trade: strings.TrimSpace(r.FormValue("trade")),
		Phone: strings.TrimSpace(r.FormValue("phone")), Email: strings.TrimSpace(r.FormValue("email")), Archived: r.FormValue("archived") == "1"}
	name, ok := checkText(in.Name, taskMaxVendor)
	if !ok {
		return in, "Give the vendor a name, up to 120 characters."
	}
	in.Name = name
	if in.Phone != "" && !e164(in.Phone) {
		return in, "Write the phone with its country code, like +15555550123."
	}
	return in, ""
}

// e164 reports whether s looks like an international phone number; the
// server checks it again.
func e164(s string) bool {
	if len(s) < 9 || len(s) > 16 || s[0] != '+' || s[1] == '0' {
		return false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (h *liveHandler) vendorCreate(w http.ResponseWriter, r *http.Request, t tasksAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	in, msg := vendorForm(r)
	if msg != "" {
		h.vendorsPage(w, r, t, "", msg, in)
		return
	}
	v, err := t.CreateTaskVendor(r.Context(), in)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.vendorsPage(w, r, t, "", friendly(err), in)
		return
	}
	redirect(w, "/work/vendors/"+url.PathEscape(v.ID)+"?notice=vendor")
}

type memberRow struct{ ID, Name string }

type vendorView struct {
	Vendor     coreclient.TaskVendor
	Form       coreclient.TaskVendorInput
	Admin      bool
	Trades     []string
	Members    []memberRow
	Candidates []coreclient.Staff // vendor sign-ins not yet linked here
}

func (h *liveHandler) vendorPage(w http.ResponseWriter, r *http.Request, t tasksAPI, id, notice, errMsg string, form *coreclient.TaskVendorInput) {
	ctx := r.Context()
	_, me := h.state()
	vs, err := t.TaskVendors(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.tasksMessage(w, r, friendly(err))
		return
	}
	v := vendorView{Admin: me.Role == "admin", Trades: taskTrades(ctx, t)}
	found := false
	for _, x := range vs {
		if x.ID == id {
			v.Vendor, found = x, true
		}
	}
	if !found {
		h.tasksMessage(w, r, friendly(&coreclient.APIError{Status: http.StatusNotFound}))
		return
	}
	v.Form = coreclient.TaskVendorInput{Name: v.Vendor.Name, Trade: v.Vendor.Trade, Phone: v.Vendor.Phone, Email: v.Vendor.Email, Archived: v.Vendor.Archived}
	if form != nil {
		v.Form = *form
	}
	if v.Admin {
		names := map[string]string{}
		var vendorStaff []coreclient.Staff
		if list, err := h.api.Staff(ctx); err == nil {
			for _, s := range list {
				names[s.ID] = s.DisplayName
				if s.Role == "vendor" {
					vendorStaff = append(vendorStaff, s)
				}
			}
		}
		ids, err := t.TaskVendorMembers(ctx, id)
		if err != nil && h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		linked := map[string]bool{}
		for _, uid := range ids {
			linked[uid] = true
			n := names[uid]
			if n == "" {
				n = "Sign-in"
			}
			v.Members = append(v.Members, memberRow{ID: uid, Name: n})
		}
		for _, s := range vendorStaff {
			if !linked[s.ID] {
				v.Candidates = append(v.Candidates, s)
			}
		}
	}
	h.render(w, r, "work_vendor", pageView{Title: "Vendors", Me: me, Nav: "work", Notice: notice, Error: errMsg, Data: &v})
}

func (h *liveHandler) vendorUpdate(w http.ResponseWriter, r *http.Request, t tasksAPI, id string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	in, msg := vendorForm(r)
	if msg != "" {
		h.vendorPage(w, r, t, id, "", msg, &in)
		return
	}
	if _, err := t.UpdateTaskVendor(r.Context(), id, in); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.vendorPage(w, r, t, id, "", friendly(err), &in)
		return
	}
	redirect(w, "/work/vendors/"+url.PathEscape(id)+"?notice=vendor")
}

func (h *liveHandler) vendorMemberAdd(w http.ResponseWriter, r *http.Request, t tasksAPI, vendorID string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	back := "/work/vendors/" + url.PathEscape(vendorID)
	userID := strings.TrimSpace(r.FormValue("user_id"))
	if userID == "" {
		h.vendorPage(w, r, t, vendorID, "", "Pick a vendor sign-in to link.", nil)
		return
	}
	if err := t.AddTaskVendorMember(r.Context(), vendorID, userID); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		redirect(w, back+"?error=failed")
		return
	}
	redirect(w, back+"?notice=member")
}

func (h *liveHandler) vendorMemberRemove(w http.ResponseWriter, r *http.Request, t tasksAPI, vendorID, userID string) {
	back := "/work/vendors/" + url.PathEscape(vendorID)
	if err := t.RemoveTaskVendorMember(r.Context(), userID); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		redirect(w, back+"?error=failed")
		return
	}
	redirect(w, back+"?notice=removed")
}

func init() {
	livePages["work"] = `{{define "content"}}{{$d := .Data}}<h1>Work</h1>
<p class="hint"><a href="/work/mine">My work</a> · <a href="/work/vendors">Vendors</a></p>
{{if $d.Off}}<p class="empty">Work orders are off on this server. When they run, work items show here.</p>
{{else if not $d.Owners}}<p class="empty">Nothing in this build takes work items yet. They show here once a module, such as property, puts work on its records.</p>
{{else}}<form class="inline" method="get" action="/work">
  <select name="owner">{{range $d.Owners}}<option value="{{.Type}}"{{if eq .Type $d.Owner.Type}} selected{{end}}>{{.Label}}</option>{{end}}</select>
  <select name="show">
    <option value="open"{{if eq $d.Show "open"}} selected{{end}}>Not finished</option>
    <option value="all"{{if eq $d.Show "all"}} selected{{end}}>All</option>
  </select>
  <button type="submit" class="quiet">Show</button>
</form>
{{if $d.Rows}}<table><thead><tr><th>Work</th><th>Kind</th><th>Priority</th><th>State</th><th>Due</th><th>Assigned to</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td class="name"><a href="/work/items/{{.ID}}">{{.Title}}</a></td>
  <td>{{.Category}}</td>
  <td>{{if .Emergency}}<span class="pill cancelled">emergency</span>{{else}}{{.Priority}}{{end}}</td>
  <td><span class="pill {{.Pill}}">{{.Word}}</span></td>
  <td>{{if .DueAt}}{{day .DueAt}}{{end}}</td>
  <td>{{.Assignee}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No {{if eq $d.Show "open"}}unfinished {{end}}work on {{$d.Owner.Label}}.</p>{{end}}
<p class="hint">New work is asked for from the record it belongs to.</p>
{{end}}{{end}}`
	livePages["work_item"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/work?owner={{$d.Item.OwnerType}}">Work</a></div>
<h1>{{$d.Item.Title}}</h1>
<p class="hint">{{$d.OwnerLabel}}{{if $d.Item.Category}}, {{$d.Item.Category}}{{end}}. Asked for {{stamp $d.Item.CreatedAt}}.
  <span class="pill {{$d.Pill}}">{{$d.Word}}</span>{{if $d.Item.Emergency}} <span class="pill cancelled">emergency</span>{{end}}</p>
<section class="panel">
  {{if $d.Item.Details}}<p class="body">{{$d.Item.Details}}</p>{{end}}
  <dl>
    <dt>Priority</dt><dd>{{$d.Item.Priority}}</dd>
    {{if $d.Item.DueAt}}<dt>Due</dt><dd>{{day $d.Item.DueAt}}</dd>{{end}}
    {{if $d.Item.ScheduledFor}}<dt>Scheduled for</dt><dd>{{stamp $d.Item.ScheduledFor}}</dd>{{end}}
    <dt>Assigned to</dt><dd>{{if $d.Assignee}}{{$d.Assignee}}{{else}}No one yet{{end}}</dd>
    {{if $d.Item.DeclineReason}}<dt>Declined because</dt><dd>{{$d.Item.DeclineReason}}</dd>{{end}}
    {{if $d.Item.ClosedAt}}<dt>Finished</dt><dd>{{stamp $d.Item.ClosedAt}}</dd>{{end}}
  </dl>
</section>
{{if and $d.Admin (eq $d.Item.Status "pending")}}<section class="panel">
  <h2>Decide</h2>
  <form class="record" method="post" action="/work/items/{{$d.Item.ID}}/approve">
    <label>Who does it <select name="assignee"><option value="">No one yet</option>
      {{range $d.People.Staff}}<option value="u:{{.ID}}">{{.DisplayName}}</option>{{end}}
      {{range $d.People.Vendors}}<option value="v:{{.ID}}">{{.Name}} (vendor)</option>{{end}}</select></label>
    <p><button type="submit">Approve</button></p>
  </form>
  <form class="record" method="post" action="/work/items/{{$d.Item.ID}}/decline">
    <label class="span2">Reason the requester sees <textarea name="reason" rows="2" maxlength="500" required></textarea></label>
    <p><button type="submit" class="quiet">Decline</button></p>
  </form>
</section>{{end}}
{{if and $d.Admin (ne $d.Item.Status "pending") $d.Moves}}<section class="panel">
  <h2>Assign</h2>
  <form class="inline" method="post" action="/work/items/{{$d.Item.ID}}/assign">
    <select name="assignee"><option value="">No one</option>
      {{range $d.People.Staff}}<option value="u:{{.ID}}"{{if eq (printf "u:%s" .ID) $d.Current}} selected{{end}}>{{.DisplayName}}</option>{{end}}
      {{range $d.People.Vendors}}<option value="v:{{.ID}}"{{if eq (printf "v:%s" .ID) $d.Current}} selected{{end}}>{{.Name}} (vendor)</option>{{end}}</select>
    <button type="submit" class="quiet">Assign</button>
  </form>
</section>{{end}}
{{if $d.Moves}}<section class="panel">
  <h2>Move</h2>
  <form class="inline" method="post" action="/work/items/{{$d.Item.ID}}/move">
    <select name="to">{{range $d.Moves}}<option value="{{.Value}}">{{.Word}}</option>{{end}}</select>
    <input type="date" name="date" value="{{$d.Today}}"> <input type="time" name="time" value="09:00">
    <button type="submit">Save</button>
  </form>
  <p class="hint">The day and time are used only when scheduling.</p>
</section>{{end}}
<section class="panel">
  <h2>Comments</h2>
  {{range $d.Comments}}<article class="note">
    <header><b>{{.Who}}</b>, {{stamp .CreatedAt}}{{if .Shared}} <span class="pill active">shared</span>{{end}}</header>
    <p class="body">{{if .ErasedAt}}<i>{{.Body}}</i>{{else}}{{.Body}}{{end}}</p>
  </article>{{else}}<p class="empty">No comments yet.</p>{{end}}
  <form class="record" method="post" action="/work/items/{{$d.Item.ID}}/comment">
    <label class="span2">Comment <textarea name="body" rows="4" maxlength="2000" required>{{$d.Draft}}</textarea></label>
    {{if $d.Item.RequesterKind}}<label><input type="checkbox" name="shared" value="1"> The requester may read it</label>{{end}}
    <p><button type="submit">Add comment</button></p>
  </form>
</section>{{end}}`
	livePages["my_work"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/work">Work</a></div>
<h1>My work</h1>
{{if $d.Off}}<p class="empty">Work orders are off on this server.</p>
{{else if $d.Rows}}<table><thead><tr><th>Work</th><th>Where</th><th>State</th><th>When</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td class="name"><a href="/work/mine/{{.ID}}">{{.Title}}</a>{{if .Emergency}} <span class="pill cancelled">emergency</span>{{end}}</td>
  <td>{{.PlaceLabel}}</td>
  <td><span class="pill {{.Pill}}">{{.Word}}</span></td>
  <td>{{if .ScheduledFor}}{{stamp .ScheduledFor}}{{else if .DueAt}}due {{day .DueAt}}{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">Nothing is assigned to you.</p>{{end}}{{end}}`
	livePages["my_work_item"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/work/mine">My work</a></div>
<h1>{{$d.Item.Title}}</h1>
<p class="hint">{{if $d.Item.Category}}{{$d.Item.Category}}. {{end}}<span class="pill {{$d.Pill}}">{{$d.Word}}</span>{{if $d.Item.Emergency}} <span class="pill cancelled">emergency</span>{{end}}</p>
<section class="panel">
  {{if $d.Item.Details}}<p class="body">{{$d.Item.Details}}</p>{{end}}
  <dl>
    {{if $d.Item.PlaceLabel}}<dt>Where</dt><dd>{{$d.Item.PlaceLabel}}{{if $d.Item.Street}}, {{$d.Item.Street}}, {{$d.Item.City}}{{if $d.Item.Region}} {{$d.Item.Region}}{{end}}{{if $d.Item.PostalCode}} {{$d.Item.PostalCode}}{{end}}{{end}}</dd>{{end}}
    {{if $d.Item.ScheduledFor}}<dt>Scheduled for</dt><dd>{{stamp $d.Item.ScheduledFor}}</dd>{{end}}
    {{if $d.Item.DueAt}}<dt>Due</dt><dd>{{day $d.Item.DueAt}}</dd>{{end}}
  </dl>
  {{if $d.CanStart}}<form class="inline" method="post" action="/work/mine/{{$d.Item.ID}}/start"><button type="submit">Start</button></form>{{end}}
  {{if $d.CanFinish}}<form class="inline" method="post" action="/work/mine/{{$d.Item.ID}}/finish"><button type="submit">Done</button></form>{{end}}
</section>
<section class="panel">
  <h2>Comments</h2>
  {{range $d.Comments}}<article class="note">
    <header><b>{{.Who}}</b>, {{stamp .CreatedAt}}</header>
    <p class="body">{{.Body}}</p>
  </article>{{else}}<p class="empty">No comments yet.</p>{{end}}
  <form class="record" method="post" action="/work/mine/{{$d.Item.ID}}/comment">
    <label class="span2">Comment for the office <textarea name="body" rows="4" maxlength="2000" required>{{$d.Draft}}</textarea></label>
    <p><button type="submit">Add comment</button></p>
  </form>
</section>{{end}}`
	livePages["work_vendors"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/work">Work</a></div>
<h1>Vendors</h1>
{{if $d.Off}}<p class="empty">Work orders are off on this server.</p>{{else}}
<p class="hint">Outside firms that may be given work. A vendor's own sign-ins see only the work given to the vendor.</p>
{{if $d.Vendors}}<table><thead><tr><th>Name</th><th>Trade</th><th>Phone</th><th>Email</th><th>State</th></tr></thead><tbody>
{{range $d.Vendors}}<tr><td class="name"><a href="/work/vendors/{{.ID}}">{{.Name}}</a></td><td>{{.Trade}}</td><td>{{.Phone}}</td><td>{{.Email}}</td>
  <td>{{if .Archived}}<span class="pill archived">archived</span>{{else}}<span class="pill active">active</span>{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No vendors yet.</p>{{end}}
{{if $d.Admin}}<section class="panel">
  <h2>Add a vendor</h2>
  <form class="record" method="post" action="/work/vendors">
    <label>Name <input name="name" maxlength="120" required value="{{$d.Form.Name}}"></label>
    <label>Trade <select name="trade"><option value="">Any</option>{{range $d.Trades}}<option value="{{.}}"{{if eq . $d.Form.Trade}} selected{{end}}>{{.}}</option>{{end}}</select></label>
    <label>Phone <input name="phone" maxlength="16" placeholder="+15555550123" value="{{$d.Form.Phone}}"></label>
    <label>Email <input name="email" type="email" maxlength="254" value="{{$d.Form.Email}}"></label>
    <p><button type="submit">Add vendor</button></p>
  </form>
</section>{{end}}{{end}}{{end}}`
	livePages["work_vendor"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/work/vendors">Vendors</a></div>
<h1>{{$d.Vendor.Name}}</h1>
{{if $d.Admin}}<section class="panel">
  <form class="record" method="post" action="/work/vendors/{{$d.Vendor.ID}}">
    <label>Name <input name="name" maxlength="120" required value="{{$d.Form.Name}}"></label>
    <label>Trade <select name="trade"><option value="">Any</option>{{range $d.Trades}}<option value="{{.}}"{{if eq . $d.Form.Trade}} selected{{end}}>{{.}}</option>{{end}}</select></label>
    <label>Phone <input name="phone" maxlength="16" placeholder="+15555550123" value="{{$d.Form.Phone}}"></label>
    <label>Email <input name="email" type="email" maxlength="254" value="{{$d.Form.Email}}"></label>
    <label><input type="checkbox" name="archived" value="1"{{if $d.Form.Archived}} checked{{end}}> Archived: no new work</label>
    <p><button type="submit">Save</button></p>
  </form>
</section>
<section class="panel">
  <h2>Sign-ins</h2>
  {{if $d.Members}}<table><tbody>{{range $d.Members}}<tr><td class="name">{{.Name}}</td>
    <td><form class="inline" method="post" action="/work/vendors/{{$d.Vendor.ID}}/members/{{.ID}}/remove"><button type="submit" class="quiet">Unlink</button></form></td></tr>{{end}}</tbody></table>
  {{else}}<p class="empty">No sign-ins linked.</p>{{end}}
  {{if $d.Candidates}}<form class="inline" method="post" action="/work/vendors/{{$d.Vendor.ID}}/members">
    <select name="user_id" required><option value="">Pick a vendor sign-in</option>{{range $d.Candidates}}<option value="{{.ID}}">{{.DisplayName}}</option>{{end}}</select>
    <button type="submit" class="quiet">Link</button>
  </form>{{else}}<p class="hint">Add a sign-in with the vendor role under Staff to link it here.</p>{{end}}
</section>
{{else}}<section class="panel"><dl>
  <dt>Trade</dt><dd>{{if $d.Vendor.Trade}}{{$d.Vendor.Trade}}{{else}}Any{{end}}</dd>
  {{if $d.Vendor.Phone}}<dt>Phone</dt><dd>{{$d.Vendor.Phone}}</dd>{{end}}
  {{if $d.Vendor.Email}}<dt>Email</dt><dd>{{$d.Vendor.Email}}</dd>{{end}}
  <dt>State</dt><dd>{{if $d.Vendor.Archived}}archived{{else}}active{{end}}</dd>
</dl></section>{{end}}{{end}}`
}
