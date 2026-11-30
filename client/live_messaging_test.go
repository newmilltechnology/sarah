//go:build !assembly || m_messaging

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

const fakeConv = "6c6c6c6c-0000-4000-8000-0000000000c1"

// messagingFake is the window's fake server with the messaging routes on.
type messagingFake struct {
	*fakeAPI
	off     bool
	status  string
	reads   []int
	sendErr error
	unread  int
	unErr   error
}

func (m *messagingFake) UnreadConversations(ctx context.Context) (int, error) {
	return m.unread, m.unErr
}

func (m *messagingFake) conv() coreclient.Conversation {
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	return coreclient.Conversation{ID: fakeConv, CustomerID: fakeClient, Subject: "SYNTH <Paperwork>", Status: m.status,
		CreatedByKind: "staff", CreatedAt: at, LastMessageAt: at.Add(time.Hour), LastSeq: 2, Unread: true}
}

func (m *messagingFake) Conversations(ctx context.Context, status, customerID string) ([]coreclient.Conversation, error) {
	if m.off {
		return nil, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	m.log("list:" + status)
	return []coreclient.Conversation{m.conv()}, nil
}
func (m *messagingFake) Conversation(ctx context.Context, id string) (coreclient.Conversation, []coreclient.Message, error) {
	if id != fakeConv {
		return coreclient.Conversation{}, nil, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	return m.conv(), []coreclient.Message{
		{ID: "m1", Seq: 1, Author: "staff", AuthorID: fakeAdmin, Body: "SYNTH Your forms are ready.", CreatedAt: at},
		{ID: "m2", Seq: 2, Author: "customer", AuthorID: fakeClient, Body: "SYNTH <script>x</script> Thanks", CreatedAt: at.Add(time.Hour),
			Attachments: []coreclient.MessageAttachment{{ID: "a1", Name: "SYNTH scan.pdf", Status: "ready"}}},
	}, nil
}
func (m *messagingFake) StartConversation(ctx context.Context, customerID, subject, body string) (coreclient.Conversation, error) {
	m.log("start:" + customerID + ":" + subject + ":" + body)
	return m.conv(), nil
}
func (m *messagingFake) SendMessage(ctx context.Context, id, body string) (coreclient.Message, error) {
	if m.sendErr != nil {
		return coreclient.Message{}, m.sendErr
	}
	m.log("send:" + id + ":" + body)
	return coreclient.Message{ID: "m3", Seq: 3, Body: body}, nil
}
func (m *messagingFake) MarkConversationRead(ctx context.Context, id string, seq int) error {
	m.reads = append(m.reads, seq)
	return nil
}
func (m *messagingFake) SetConversationOpen(ctx context.Context, id string, open bool) error {
	if open {
		m.log("reopen:" + id)
	} else {
		m.log("close:" + id)
	}
	return nil
}

func signedInMessaging(t *testing.T, role string) (*liveHandler, *messagingFake) {
	t.Helper()
	m := &messagingFake{fakeAPI: &fakeAPI{role: role}, status: "open"}
	h := newLiveHandler(m, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, m
}

func (m *messagingFake) called(s string) bool {
	for _, c := range m.calls {
		if c == s {
			return true
		}
	}
	return false
}

func TestMessagesOff(t *testing.T) {
	h, m := signedInMessaging(t, "admin")
	m.off = true
	body := send(h, http.MethodGet, "/messages", nil).Body.String()
	if !strings.Contains(body, "messaging is off") || strings.Contains(body, "New message") {
		t.Fatal("off page not shown")
	}
	if !strings.Contains(body, `href="/messages">Messages</a>`) {
		t.Fatal("no nav link")
	}
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/messages", nil).Body.String(); !strings.Contains(body, "messaging is off") {
		t.Fatal("no-messaging API not shown as off")
	}
}

func TestMessagesInboxAndStart(t *testing.T) {
	h, m := signedInMessaging(t, "front_desk")
	rec := send(h, http.MethodGet, "/messages", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "SYNTH &lt;Paperwork&gt;") || !strings.Contains(body, "SYNTH &lt;Alder&gt;") ||
		!strings.Contains(body, ">new</span>") || !m.called("list:open") {
		t.Fatalf("inbox = %d %s", rec.Code, body)
	}
	send(h, http.MethodGet, "/messages?status=all", nil)
	if !m.called("list:") {
		t.Fatal("all did not list both")
	}
	// A missing subject stays on the page with what was typed.
	rec = send(h, http.MethodPost, "/messages", url.Values{"customer_id": {fakeClient}, "subject": {" "}, "body": {"SYNTH kept"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "SYNTH kept") || len(m.calls) > 3 && m.called("start:") {
		t.Fatal("bad form was sent or the draft was lost")
	}
	rec = send(h, http.MethodPost, "/messages", url.Values{"customer_id": {fakeClient}, "subject": {" SYNTH Hello "}, "body": {"SYNTH Body"}})
	if loc := rec.Header().Get("Location"); loc != "/messages/"+fakeConv+"?notice=sent" || !m.called("start:"+fakeClient+":SYNTH Hello:SYNTH Body") {
		t.Fatalf("start went to %q, calls %v", loc, m.calls)
	}
	if strings.Contains(rec.Header().Get("Location"), "SYNTH") {
		t.Fatal("content in the address")
	}
}

func TestConversationReadReplyClose(t *testing.T) {
	h, m := signedInMessaging(t, "admin")
	rec := send(h, http.MethodGet, "/messages/"+fakeConv, nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "<b>You</b>") || !strings.Contains(body, "SYNTH &lt;script&gt;x&lt;/script&gt; Thanks") ||
		strings.Contains(body, "<script>x") || !strings.Contains(body, "SYNTH scan.pdf") || !strings.Contains(body, "Close conversation") {
		t.Fatalf("conversation = %d %s", rec.Code, body)
	}
	if len(m.reads) != 1 || m.reads[0] != 2 {
		t.Fatalf("read marks = %v", m.reads)
	}
	rec = send(h, http.MethodPost, "/messages/"+fakeConv+"/reply", url.Values{"body": {"SYNTH Reply"}})
	if rec.Header().Get("Location") != "/messages/"+fakeConv+"?notice=sent" || !m.called("send:"+fakeConv+":SYNTH Reply") {
		t.Fatalf("reply = %q", rec.Header().Get("Location"))
	}
	// A refused reply keeps the draft.
	m.sendErr = &coreclient.APIError{Status: 400, Code: "invalid"}
	rec = send(h, http.MethodPost, "/messages/"+fakeConv+"/reply", url.Values{"body": {"SYNTH Draft kept"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "SYNTH Draft kept") {
		t.Fatal("draft lost")
	}
	rec = send(h, http.MethodPost, "/messages/"+fakeConv+"/close", url.Values{})
	if rec.Header().Get("Location") != "/messages/"+fakeConv+"?notice=closed" || !m.called("close:"+fakeConv) {
		t.Fatalf("close = %q", rec.Header().Get("Location"))
	}
	m.status = "closed"
	if body := send(h, http.MethodGet, "/messages/"+fakeConv, nil).Body.String(); !strings.Contains(body, "Open again") {
		t.Fatal("closed conversation has no reopen")
	}
	if rec := send(h, http.MethodGet, "/messages/"+fakeConv+"/nope", nil); rec.Code != 404 {
		t.Fatalf("unknown action = %d", rec.Code)
	}
	if body := send(h, http.MethodGet, "/messages/6c6c6c6c-0000-4000-8000-0000000000ff", nil).Body.String(); !strings.Contains(body, "Not found") {
		t.Fatal("unknown conversation not reported")
	}
}

func TestMessagesNotInPropertyBuild(t *testing.T) {
	for _, k := range navKeys(coreclient.Me{Build: "property"}) {
		if k == "messages" {
			t.Fatal("property build shows messages")
		}
	}
}

func TestMessagesNavBadge(t *testing.T) {
	h, m := signedInMessaging(t, "front_desk")
	m.unread = 3
	body := send(h, http.MethodGet, "/messages", nil).Body.String()
	if !strings.Contains(body, `Messages <span class="badge">3</span>`) {
		t.Fatal("no unread badge")
	}
	m.unread = 0
	if body := send(h, http.MethodGet, "/messages", nil).Body.String(); strings.Contains(body, `Messages <span class="badge">`) {
		t.Fatal("badge shown at zero")
	}
	m.unread, m.unErr = 5, &coreclient.APIError{Status: 404}
	if body := send(h, http.MethodGet, "/messages", nil).Body.String(); strings.Contains(body, `Messages <span class="badge">`) {
		t.Fatal("badge shown on an error")
	}
	// A server without messaging shows no count.
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/", nil).Body.String(); strings.Contains(body, `Messages <span class="badge">`) {
		t.Fatal("badge without messaging")
	}
}
