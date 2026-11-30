//go:build !assembly || m_messaging

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"newmill-platform/client/coreclient"
)

// The Messages pages: secure two-way messages between staff and customers.
// They ask the server's messaging routes, which answer 404 when the server
// does not carry the messaging module; the pages then say messaging is off.
// The server decides who may read and write what; the pages only show what
// it answers. Subjects and bodies are shown and kept nowhere: not in the
// address, a cookie or a file.

// messagingAPI is what the Messages pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type messagingAPI interface {
	Conversations(ctx context.Context, status, customerID string) ([]coreclient.Conversation, error)
	Conversation(ctx context.Context, id string) (coreclient.Conversation, []coreclient.Message, error)
	StartConversation(ctx context.Context, customerID, subject, body string) (coreclient.Conversation, error)
	SendMessage(ctx context.Context, conversationID, body string) (coreclient.Message, error)
	MarkConversationRead(ctx context.Context, conversationID string, seq int) error
	SetConversationOpen(ctx context.Context, conversationID string, open bool) error
}

var _ messagingAPI = (*coreclient.Client)(nil)

// messagingOff is the pages' text when the server does not carry messaging.
const messagingOff = "Secure messaging is off on this server."

// Notices chosen by a code in the address, never by text from it.
var messagingNotices = map[string]string{
	"sent":     "Sent. The customer gets an alert that a message is waiting; the alert never says what it says.",
	"closed":   "Closed. The customer can read it but not reply. Sending a new message opens it again.",
	"reopened": "Open again.",
	"failed":   "The server could not do that.",
}

// Limits the pages check before asking the server, which checks them again.
const (
	msgMaxSubject = 200
	msgMaxBody    = 10000
)

func (h *liveHandler) messagingAPI() (messagingAPI, bool) {
	m, ok := h.api.(messagingAPI)
	return m, ok
}

// messagingRoutes serves everything under /messages.
func (h *liveHandler) messagingRoutes(w http.ResponseWriter, r *http.Request) {
	m, ok := h.messagingAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Messages", Me: me, Nav: "messages", Error: messagingOff})
		return
	}
	path := r.URL.Path
	post := r.Method == http.MethodPost
	switch {
	case path == "/messages" && !post:
		q := r.URL.Query()
		h.messagesPage(w, r, m, q.Get("status"), messagingNotices[q.Get("notice")], "", newConvForm{CustomerID: q.Get("customer")})
	case path == "/messages" && post:
		h.messagesStart(w, r, m)
	case strings.HasPrefix(path, "/messages/"):
		id, action, _ := strings.Cut(strings.TrimPrefix(path, "/messages/"), "/")
		switch {
		case id == "":
			writePlain(w, http.StatusNotFound, "not found\n")
		case action == "" && !post:
			q := r.URL.Query()
			h.conversationPage(w, r, m, id, messagingNotices[q.Get("notice")], messagingNotices[q.Get("error")], "")
		case action == "reply" && post:
			h.messagesReply(w, r, m, id)
		case (action == "close" || action == "reopen") && post:
			h.messagesSetOpen(w, r, m, id, action == "reopen")
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// messagingOffErr reports whether err means the server does not carry messaging.
func messagingOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

type convRow struct {
	coreclient.Conversation
	Customer string
}

type newConvForm struct {
	CustomerID, Subject, Body string
}

type messagesView struct {
	Off       bool
	Status    string // open, closed or all
	Rows      []convRow
	Customers []coreclient.ClientSummary
	Form      newConvForm
}

// customerNames maps customer ids to the labels the window shows; a
// customer the caller may not list shows as "Customer".
func (h *liveHandler) customerNames(ctx context.Context) ([]coreclient.ClientSummary, map[string]string) {
	names := map[string]string{}
	list, err := h.api.Clients(ctx)
	if err != nil {
		return nil, names
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].FullName() < list[j].FullName() })
	for _, c := range list {
		names[c.ID] = c.Label()
	}
	return list, names
}

func msgName(names map[string]string, id, fallback string) string {
	if n, ok := names[id]; ok && n != "" {
		return n
	}
	return fallback
}

func (h *liveHandler) messagesPage(w http.ResponseWriter, r *http.Request, m messagingAPI, status, notice, errMsg string, form newConvForm) {
	ctx := r.Context()
	_, me := h.state()
	if status != "closed" && status != "all" {
		status = "open"
	}
	v := messagesView{Status: status, Form: form}
	page := pageView{Title: "Messages", Me: me, Nav: "messages", Notice: notice, Error: errMsg, Data: &v}
	want := status
	if want == "all" {
		want = ""
	}
	convs, err := m.Conversations(ctx, want, "")
	if err != nil {
		if messagingOffErr(err) {
			v.Off = true
			h.render(w, r, "messages", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	customers, names := h.customerNames(ctx)
	v.Customers = customers
	for _, c := range convs {
		v.Rows = append(v.Rows, convRow{Conversation: c, Customer: msgName(names, c.CustomerID, "Customer")})
	}
	h.render(w, r, "messages", page)
}

// checkText trims s and checks it is present and at most max characters.
func checkText(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, s != "" && len([]rune(s)) <= max
}

func (h *liveHandler) messagesStart(w http.ResponseWriter, r *http.Request, m messagingAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	form := newConvForm{CustomerID: strings.TrimSpace(r.FormValue("customer_id")), Subject: r.FormValue("subject"), Body: r.FormValue("body")}
	subject, okS := checkText(form.Subject, msgMaxSubject)
	body, okB := checkText(form.Body, msgMaxBody)
	if form.CustomerID == "" || !okS || !okB {
		h.messagesPage(w, r, m, "open", "", "Pick a customer, and write a subject (up to 200 characters) and a message.", form)
		return
	}
	c, err := m.StartConversation(r.Context(), form.CustomerID, subject, body)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.messagesPage(w, r, m, "open", "", friendly(err), form)
		return
	}
	redirect(w, "/messages/"+url.PathEscape(c.ID)+"?notice=sent")
}

type msgRow struct {
	coreclient.Message
	Who   string
	Staff bool
}

type conversationView struct {
	Conv     coreclient.Conversation
	Customer string
	Rows     []msgRow
	Draft    string
}

func (h *liveHandler) conversationPage(w http.ResponseWriter, r *http.Request, m messagingAPI, id, notice, errMsg, draft string) {
	ctx := r.Context()
	_, me := h.state()
	conv, msgs, err := m.Conversation(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: "Messages", Me: me, Nav: "messages", Error: friendly(err)})
		return
	}
	_, names := h.customerNames(ctx)
	staff := map[string]string{}
	if list, err := h.api.Staff(ctx); err == nil {
		for _, s := range list {
			staff[s.ID] = s.DisplayName
		}
	}
	v := conversationView{Conv: conv, Customer: msgName(names, conv.CustomerID, "Customer"), Draft: draft}
	for _, x := range msgs {
		row := msgRow{Message: x, Staff: x.Author == "staff"}
		switch {
		case row.Staff && x.AuthorID == me.UserID:
			row.Who = "You"
		case row.Staff:
			row.Who = msgName(staff, x.AuthorID, "Staff")
		default:
			row.Who = v.Customer
		}
		v.Rows = append(v.Rows, row)
	}
	// Showing the page marks it read for this staff member. A failed mark
	// leaves it unread; the page still shows.
	if conv.LastSeq > 0 {
		if err := m.MarkConversationRead(ctx, conv.ID, conv.LastSeq); err != nil && h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
	}
	h.render(w, r, "conversation", pageView{Title: "Messages", Me: me, Nav: "messages", Notice: notice, Error: errMsg, Data: &v})
}

func (h *liveHandler) messagesReply(w http.ResponseWriter, r *http.Request, m messagingAPI, id string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	raw := r.FormValue("body")
	body, ok := checkText(raw, msgMaxBody)
	if !ok {
		h.conversationPage(w, r, m, id, "", "Write a message of up to 10,000 characters.", raw)
		return
	}
	if _, err := m.SendMessage(r.Context(), id, body); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.conversationPage(w, r, m, id, "", friendly(err), raw)
		return
	}
	redirect(w, "/messages/"+url.PathEscape(id)+"?notice=sent")
}

func (h *liveHandler) messagesSetOpen(w http.ResponseWriter, r *http.Request, m messagingAPI, id string, open bool) {
	back := "/messages/" + url.PathEscape(id)
	if err := m.SetConversationOpen(r.Context(), id, open); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		redirect(w, back+"?error=failed")
		return
	}
	if open {
		redirect(w, back+"?notice=reopened")
		return
	}
	redirect(w, back+"?notice=closed")
}

func init() {
	livePages["messages"] = `{{define "content"}}{{$d := .Data}}<h1>Messages</h1>
{{if $d.Off}}<p class="empty">Secure messaging is off on this server. When it runs, conversations with customers show here.</p>{{else}}
<p class="hint">Secure messages with customers. A customer gets an alert that a message is waiting, never what it says, and reads it in the portal.</p>
<form class="inline" method="get" action="/messages">
  <select name="status">
    <option value="open"{{if eq $d.Status "open"}} selected{{end}}>Open</option>
    <option value="closed"{{if eq $d.Status "closed"}} selected{{end}}>Closed</option>
    <option value="all"{{if eq $d.Status "all"}} selected{{end}}>All</option>
  </select>
  <button type="submit" class="quiet">Show</button>
</form>
{{if $d.Rows}}<table><thead><tr><th>Customer</th><th>Subject</th><th>Last message</th><th>State</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td class="name">{{.Customer}}</td>
  <td><a href="/messages/{{.ID}}">{{if .Unread}}<b>{{.Subject}}</b>{{else}}{{.Subject}}{{end}}</a>{{if .Unread}} <span class="pill active">new</span>{{end}}</td>
  <td>{{stamp .LastMessageAt}}</td>
  <td><span class="pill {{if eq .Status "open"}}confirmed{{else}}archived{{end}}">{{.Status}}</span></td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No {{if eq $d.Status "all"}}{{else}}{{$d.Status}} {{end}}conversations.</p>{{end}}
<section class="panel">
  <h2>New message</h2>
  {{if $d.Customers}}<form class="record" method="post" action="/messages">
    <label>Customer <select name="customer_id" required><option value="">Pick a customer</option>{{range $d.Customers}}<option value="{{.ID}}"{{if eq .ID $d.Form.CustomerID}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
    <label>Subject <input name="subject" maxlength="200" required value="{{$d.Form.Subject}}"></label>
    <label class="span2">Message <textarea name="body" rows="6" maxlength="10000" required>{{$d.Form.Body}}</textarea></label>
    <p><button type="submit">Send</button></p>
  </form>{{else}}<p class="empty">No customers you may write to.</p>{{end}}
</section>
{{end}}{{end}}`
	livePages["conversation"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/messages">Messages</a></div>
<h1>{{$d.Conv.Subject}}</h1>
<p class="hint">With {{$d.Customer}}. Started {{stamp $d.Conv.CreatedAt}}. <span class="pill {{if eq $d.Conv.Status "open"}}confirmed{{else}}archived{{end}}">{{$d.Conv.Status}}</span></p>
<section class="panel">
{{range $d.Rows}}<article class="note">
  <header><b>{{.Who}}</b>, {{stamp .CreatedAt}}</header>
  <p class="body">{{.Body}}</p>
  {{if .Attachments}}<ul class="hint">{{range .Attachments}}<li>{{.Name}} ({{.Status}})</li>{{end}}</ul>{{end}}
</article>{{end}}
</section>
<section class="panel">
  <h2>Reply</h2>
  <form class="record" method="post" action="/messages/{{$d.Conv.ID}}/reply">
    <label class="span2">Message <textarea name="body" rows="5" maxlength="10000" required>{{$d.Draft}}</textarea></label>
    <p><button type="submit">Send</button>{{if eq $d.Conv.Status "closed"}} <span class="hint">Sending opens the conversation again.</span>{{end}}</p>
  </form>
  {{if eq $d.Conv.Status "open"}}<form class="inline" method="post" action="/messages/{{$d.Conv.ID}}/close"><button type="submit" class="quiet">Close conversation</button></form>
  {{else}}<form class="inline" method="post" action="/messages/{{$d.Conv.ID}}/reopen"><button type="submit" class="quiet">Open again</button></form>{{end}}
</section>{{end}}`
}
