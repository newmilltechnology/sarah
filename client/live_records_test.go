package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeRecItem = "7e7e7e7e-0000-4000-8000-0000000000b1"
	fakeRecMove = "7e7e7e7e-0000-4000-8000-0000000000b2"
)

// recordsFake is the window's fake server with one record module on.
type recordsFake struct {
	*fakeAPI
	off       bool
	refuse    error
	moveWrite bool
}

func (f *recordsFake) RecordSchema(ctx context.Context, module string) (coreclient.RecordSchema, error) {
	if f.off {
		return coreclient.RecordSchema{}, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	return coreclient.RecordSchema{Module: module, Label: "SYNTH kit", Kinds: []coreclient.RecordKind{
		{Name: "item", Label: "Item", Plural: "Items", Write: true, Statuses: []string{"active", "retired"},
			Moves: map[string][]string{"active": {"retired"}},
			Fields: []coreclient.RecordField{{Key: "name", Label: "Name", Type: "text", Required: true, List: true},
				{Key: "owner", Label: "Owner", Type: "ref", RefType: "customer", List: true},
				{Key: "kind", Label: "Kind", Type: "choice", Choices: []string{"a", "b"}},
				{Key: "notes", Label: "Notes", Type: "longtext"}}},
		{Name: "move", Label: "Move", Plural: "Moves", Parent: "item", AppendOnly: true, Write: f.moveWrite,
			Fields: []coreclient.RecordField{{Key: "qty", Label: "Quantity", Type: "int", Required: true, Min: -10, Max: 10, List: true}}},
	}, Views: []coreclient.RecordView{{Key: "stock", Label: "Stock", Hint: "SYNTH hint"}}}, nil
}

func (f *recordsFake) Records(ctx context.Context, module, kind string, q coreclient.RecordQuery) ([]coreclient.Record, error) {
	f.log("list:" + kind + ":" + q.Search + ":" + q.Status)
	return []coreclient.Record{{ID: fakeRecItem, Kind: "item", Status: "active", Version: 2,
		Fields: map[string]string{"name": "SYNTH <widget>", "owner": fakeClient}}}, nil
}

func (f *recordsFake) CreateRecord(ctx context.Context, module, kind, parentID string, fields map[string]string) (coreclient.Record, error) {
	if f.refuse != nil {
		return coreclient.Record{}, f.refuse
	}
	f.log("create:" + kind + ":" + parentID + ":" + fields["name"] + fields["qty"])
	return coreclient.Record{ID: fakeRecItem, Kind: kind}, nil
}

func (f *recordsFake) GetRecord(ctx context.Context, module, id string) (coreclient.RecordDetail, error) {
	f.log("get:" + id)
	return coreclient.RecordDetail{
		Record: coreclient.Record{ID: fakeRecItem, Kind: "item", Status: "active", Version: 2, CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
			Fields: map[string]string{"name": "SYNTH <widget>", "notes": "line one\nline two", "owner": fakeClient}},
		Children: map[string][]coreclient.Record{"move": {{ID: fakeRecMove, Kind: "move", ParentID: fakeRecItem, Fields: map[string]string{"qty": "-3"}}}},
	}, nil
}

func (f *recordsFake) UpdateRecord(ctx context.Context, module, id string, version int, fields map[string]string) (coreclient.Record, error) {
	f.log("update:" + id + ":" + strconv.Itoa(version) + ":" + fields["name"])
	return coreclient.Record{}, nil
}

func (f *recordsFake) MoveRecord(ctx context.Context, module, id string, version int, status string) (coreclient.Record, error) {
	if f.refuse != nil {
		return coreclient.Record{}, f.refuse
	}
	f.log("move:" + id + ":" + strconv.Itoa(version) + ":" + status)
	return coreclient.Record{}, nil
}

func (f *recordsFake) RecordReport(ctx context.Context, module, key string) (coreclient.RecordTable, error) {
	return coreclient.RecordTable{Title: "Stock", Columns: []string{"Item", "Owner", "On hand"}, Rows: [][]string{{"@ref:synthkit.item:" + fakeRecItem, "@ref:customer:" + fakeClient, "7"}}, IDs: []string{fakeRecItem}}, nil
}

func (f *recordsFake) called(c string) bool {
	for _, x := range f.calls {
		if x == c {
			return true
		}
	}
	return false
}

func signedInRecords(t *testing.T, role string) (*liveHandler, *recordsFake) {
	t.Helper()
	f := &recordsFake{fakeAPI: &fakeAPI{role: role}}
	h := newLiveHandler(f, time.UTC)
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, f
}

// sendRecords calls the record pages as the module's window would.
func sendRecords(h *liveHandler, method, path string, form url.Values) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.recordRoutes(w, r, "synthkit", "SYNTH kit")
	return w
}

func TestRecordPagesListAndCreate(t *testing.T) {
	h, f := signedInRecords(t, "admin")
	if rec := sendRecords(h, "GET", "/r/synthkit", nil); rec.Header().Get("Location") != "/r/synthkit/k/item" {
		t.Fatalf("home went to %q", rec.Header().Get("Location"))
	}
	body := sendRecords(h, "GET", "/r/synthkit/k/item?q=wid&status=active", nil).Body.String()
	if !f.called("list:item:wid:active") || !strings.Contains(body, "SYNTH &lt;widget&gt;") || !strings.Contains(body, "New item") ||
		!strings.Contains(body, `href="/r/synthkit/report/stock"`) || !strings.Contains(body, `href="/r/synthkit/rec/`+fakeRecItem+`"`) {
		t.Fatalf("list = %s", body)
	}
	rec := sendRecords(h, "POST", "/r/synthkit/k/item", url.Values{"f_name": {"SYNTH new"}, "f_kind": {"a"}})
	if rec.Header().Get("Location") != "/r/synthkit/rec/"+fakeRecItem+"?notice=saved" || !f.called("create:item::SYNTH new") {
		t.Fatalf("create = %q %v", rec.Header().Get("Location"), f.calls)
	}
	f.refuse = &coreclient.APIError{Status: 400, Code: "invalid"}
	body = sendRecords(h, "POST", "/r/synthkit/k/item", url.Values{"f_name": {"SYNTH kept"}}).Body.String()
	if !strings.Contains(body, "Something in the form") || !strings.Contains(body, `value="SYNTH kept"`) {
		t.Fatalf("refused create = %s", body)
	}
	if rec := sendRecords(h, "POST", "/r/synthkit/k/move", url.Values{"parent": {fakeRecItem}, "f_qty": {"1"}}); rec.Code != 404 {
		t.Fatalf("move without write = %d", rec.Code)
	}
	if rec := sendRecords(h, "GET", "/r/synthkit/k/nope", nil); rec.Code != 404 {
		t.Fatalf("unknown kind = %d", rec.Code)
	}
	f.off = true
	if body := sendRecords(h, "GET", "/r/synthkit/k/item", nil).Body.String(); !strings.Contains(body, "SYNTH kit is off") {
		t.Fatal("off not said")
	}
}

func TestRecordPagesDetailMoveEdit(t *testing.T) {
	h, f := signedInRecords(t, "admin")
	f.moveWrite = true
	body := sendRecords(h, "GET", "/r/synthkit/rec/"+fakeRecItem+"?notice=saved", nil).Body.String()
	if !strings.Contains(body, "Saved.") || !strings.Contains(body, "Mark retired") || !strings.Contains(body, "Change this item") ||
		!strings.Contains(body, "Add move") || !strings.Contains(body, "-3") || !strings.Contains(body, "line one\nline two") {
		t.Fatalf("detail = %s", body)
	}
	rec := sendRecords(h, "POST", "/r/synthkit/rec/"+fakeRecItem+"/move", url.Values{"version": {"2"}, "status": {"retired"}})
	if rec.Header().Get("Location") != "/r/synthkit/rec/"+fakeRecItem+"?notice=moved" || !f.called("move:"+fakeRecItem+":2:retired") {
		t.Fatalf("move = %q", rec.Header().Get("Location"))
	}
	rec = sendRecords(h, "POST", "/r/synthkit/rec/"+fakeRecItem, url.Values{"kind": {"item"}, "version": {"2"}, "f_name": {"SYNTH renamed"}})
	if rec.Header().Get("Location") != "/r/synthkit/rec/"+fakeRecItem+"?notice=saved" || !f.called("update:"+fakeRecItem+":2:SYNTH renamed") {
		t.Fatalf("update = %q", rec.Header().Get("Location"))
	}
	if rec := sendRecords(h, "POST", "/r/synthkit/rec/"+fakeRecMove, url.Values{"kind": {"move"}, "version": {"1"}}); rec.Code != 400 {
		t.Fatalf("append-only edit = %d", rec.Code)
	}
	rec = sendRecords(h, "POST", "/r/synthkit/k/move", url.Values{"parent": {fakeRecItem}, "f_qty": {"4"}})
	if rec.Header().Get("Location") != "/r/synthkit/rec/"+fakeRecItem+"?notice=added" || !f.called("create:move:"+fakeRecItem+":4") {
		t.Fatalf("child = %q", rec.Header().Get("Location"))
	}
	f.refuse = &coreclient.APIError{Status: 409, Code: "conflict"}
	if body := sendRecords(h, "POST", "/r/synthkit/rec/"+fakeRecItem+"/move", url.Values{"version": {"1"}, "status": {"retired"}}).Body.String(); !strings.Contains(body, "That was refused") {
		t.Fatal("conflict not explained")
	}
	if rec := sendRecords(h, "POST", "/r/synthkit/rec/x/move", url.Values{"version": {"1"}, "status": {"retired"}}); rec.Code != 400 {
		t.Fatalf("bad id = %d", rec.Code)
	}
	body = sendRecords(h, "GET", "/r/synthkit/report/stock", nil).Body.String()
	if !strings.Contains(body, "SYNTH hint") || !strings.Contains(body, "On hand") || !strings.Contains(body, "<td>SYNTH &lt;widget&gt;</td>") || !strings.Contains(body, "SYNTH &lt;Alder&gt;") || !strings.Contains(body, `href="/r/synthkit/rec/`+fakeRecItem+`"`) {
		t.Fatalf("report = %s", body)
	}
	if !recordStaff(coreclient.Me{Role: "front_desk"}) || !recordStaff(coreclient.Me{Role: "technician"}) || !recordStaff(coreclient.Me{Role: "trainer"}) ||
		recordStaff(coreclient.Me{Role: "vendor"}) || recordStaff(coreclient.Me{Role: "instructor"}) {
		t.Fatal("staff link roles")
	}
}

func TestRecordWindowRegisters(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a bad module name registered")
		}
	}()
	registerRecordWindow("Bad Name", "x", nil)
}

// A reference the role cannot name shows as not shown, never as its id.
func TestDisplayUnnamedRef(t *testing.T) {
	f := coreclient.RecordField{Key: "owner", Type: "ref", RefType: "customer"}
	id := "5f0c1d2e-3a4b-4c5d-8e6f-7a8b9c0d1e2f"
	if got := display(f, id, refNames{"customer": {id: "SYNTH Owner"}}); got != "SYNTH Owner" {
		t.Fatal(got)
	}
	if got := display(f, id, refNames{}); got != "(not shown)" {
		t.Fatal(got)
	}
	if got := display(f, "", refNames{}); got != "" {
		t.Fatal(got)
	}
}

// An edit form keeps a reference the role cannot name (an empty customer
// list, as a technician gets): the value is offered as not shown and
// selected, so the form posts it back unchanged.
func TestFormKeepsUnnamedRef(t *testing.T) {
	id := "5f0c1d2e-3a4b-4c5d-8e6f-7a8b9c0d1e2f"
	k := coreclient.RecordKind{Fields: []coreclient.RecordField{{Key: "owner", Label: "Customer", Type: "ref", RefType: "customer", Required: true}}}
	h := &liveHandler{}
	in := h.formFor(k, map[string]string{"owner": id}, refNames{"customer": {}})
	if len(in) != 1 || in[0].Kind != "select" || len(in[0].Options) != 1 {
		t.Fatalf("inputs = %+v", in)
	}
	if o := in[0].Options[0]; o.Value != id || o.Label != "(not shown)" || !o.Selected {
		t.Fatalf("option = %+v", o)
	}
	named := h.formFor(k, map[string]string{"owner": id}, refNames{"customer": {id: "SYNTH Owner"}})
	if len(named[0].Options) != 1 || named[0].Options[0].Label != "SYNTH Owner" || !named[0].Options[0].Selected {
		t.Fatalf("named = %+v", named[0].Options)
	}
	if empty := h.formFor(k, nil, refNames{"customer": {}}); len(empty[0].Options) != 0 {
		t.Fatalf("a new record offers %+v", empty[0].Options)
	}
}
