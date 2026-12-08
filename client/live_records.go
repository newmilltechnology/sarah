package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The record modules' pages (internal/recordkit), one set for every module
// built on the record kit, under /r/<module>: a kind's list with search and
// a form for a new record, a record with its children, its status moves and
// its edit form, and the module's reports. The pages are drawn from the
// schema the server answers, so they show only the kinds and reports the
// signed-in role may use; the server checks every call again. A module's
// own window file registers it with registerRecordWindow, under its own
// build tag; this file registers nothing.

// recordsAPI is what the record pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type recordsAPI interface {
	RecordSchema(ctx context.Context, module string) (coreclient.RecordSchema, error)
	Records(ctx context.Context, module, kind string, q coreclient.RecordQuery) ([]coreclient.Record, error)
	CreateRecord(ctx context.Context, module, kind, parentID string, fields map[string]string) (coreclient.Record, error)
	GetRecord(ctx context.Context, module, id string) (coreclient.RecordDetail, error)
	UpdateRecord(ctx context.Context, module, id string, version int, fields map[string]string) (coreclient.Record, error)
	MoveRecord(ctx context.Context, module, id string, version int, status string) (coreclient.Record, error)
	RecordReport(ctx context.Context, module, key string) (coreclient.RecordTable, error)
}

var _ recordsAPI = (*coreclient.Client)(nil)

// clientsLister is the customers list, for a field that points at one.
type clientsLister interface {
	Clients(ctx context.Context) ([]coreclient.ClientSummary, error)
}

var (
	recordNameRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
	recordKeyRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	recordIDRE   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Notices chosen by a code in the address, never by text from it.
var recordNotices = map[string]string{
	"saved": "Saved.",
	"added": "Added.",
	"moved": "Status changed.",
}

// registerRecordWindow adds a record module's pages and its nav link.
func registerRecordWindow(module, label string, show func(coreclient.Me) bool) {
	if !recordNameRE.MatchString(module) || label == "" {
		panic("window: bad record module " + module)
	}
	base := "/r/" + module
	registerWindow(windowModule{
		Name: module, Show: show,
		Nav:       []navLink{{Key: module, Label: label, Href: base}},
		Match:     prefixMatch(base),
		Serve:     func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.recordRoutes(w, r, module, label) },
		BodyLimit: func(string) int64 { return 96 << 10 },
	})
}

// recordStaff is every staff role but outside vendors and swim
// instructors: the default for a record module's link (the server
// decides what each role may read). The suites' technician, attendant and
// trainer are module roles; their modules grant them what they may see.
func recordStaff(me coreclient.Me) bool {
	switch me.Role {
	case "admin", "clinician", "front_desk", "maintenance_tech", "technician", "attendant", "trainer":
		return true
	}
	return false
}

// recordPage is what one record module page knows of where it is.
type recordPage struct {
	Module, Label, Base string
	Schema              coreclient.RecordSchema
	Tabs                []recordTab
}

type recordTab struct {
	Label, Href string
	Current     bool
}

func (h *liveHandler) recordRoutes(w http.ResponseWriter, r *http.Request, module, label string) {
	_, me := h.state()
	api, ok := h.api.(recordsAPI)
	if !ok {
		h.render(w, r, "message", pageView{Title: label, Me: me, Nav: module, Error: label + " is off on this server."})
		return
	}
	post := r.Method == http.MethodPost
	if post {
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
	}
	base := "/r/" + module
	rest := strings.TrimPrefix(r.URL.Path, base)
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if rest == "" || rest == "/" {
		parts = nil
	}
	schema, err := api.RecordSchema(r.Context(), module)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		msg := recordFriendly(err)
		var apiErr *coreclient.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			msg = label + " is off on this server."
		}
		h.render(w, r, "message", pageView{Title: label, Me: me, Nav: module, Error: msg})
		return
	}
	pg := recordPage{Module: module, Label: label, Base: base, Schema: schema}
	switch {
	case len(parts) == 0 && !post:
		for _, k := range schema.Kinds {
			if k.Parent == "" {
				redirect(w, base+"/k/"+k.Name)
				return
			}
		}
		if len(schema.Views) > 0 {
			redirect(w, base+"/report/"+schema.Views[0].Key)
			return
		}
		h.render(w, r, "message", pageView{Title: label, Me: me, Nav: module, Error: "Nothing here for your role."})
	case len(parts) == 2 && parts[0] == "k" && !post:
		h.recordListPage(w, r, api, pg, parts[1], "", nil)
	case len(parts) == 2 && parts[0] == "k" && post:
		h.recordCreate(w, r, api, pg, parts[1])
	case len(parts) == 2 && parts[0] == "rec" && !post:
		h.recordDetailPage(w, r, api, pg, parts[1], "", nil)
	case len(parts) == 2 && parts[0] == "rec" && post:
		h.recordUpdate(w, r, api, pg, parts[1])
	case len(parts) == 3 && parts[0] == "rec" && parts[2] == "move" && post:
		h.recordMove(w, r, api, pg, parts[1])
	case len(parts) == 2 && parts[0] == "report" && !post:
		h.recordReportPage(w, r, api, pg, parts[1])
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// recordFriendly says a refusal in the record pages' words.
func recordFriendly(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusConflict:
			return "That was refused: it changed since this page was read, or it breaks a rule of this module (such as stock below zero or a double booking). Open the page again and check."
		case http.StatusBadRequest:
			return "Something in the form is not right. Check the required fields, dates (YYYY-MM-DD) and numbers, and try again."
		}
	}
	return friendly(err)
}

func (pg recordPage) tabs(current string) []recordTab {
	var out []recordTab
	for _, k := range pg.Schema.Kinds {
		if k.Parent == "" {
			out = append(out, recordTab{Label: k.Plural, Href: pg.Base + "/k/" + k.Name, Current: current == "k/"+k.Name})
		}
	}
	for _, v := range pg.Schema.Views {
		out = append(out, recordTab{Label: v.Label, Href: pg.Base + "/report/" + v.Key, Current: current == "report/"+v.Key})
	}
	return out
}

// humanStatus writes a status key in words: "in_progress" is "in progress".
func humanStatus(s string) string { return strings.ReplaceAll(s, "_", " ") }

// recordOption is one choice of a select.
type recordOption struct {
	Value, Label string
	Selected     bool
}

// recordInput is one field of a form.
type recordInput struct {
	Key, Label, Hint, Value string
	Kind                    string // text, longtext, date, number, money, select, bool
	Required                bool
	Min, Max                string
	MaxLen                  int
	Options                 []recordOption
}

// recordForm is a form for a new record or an edit.
type recordForm struct {
	Action, Submit, ParentID, Title string
	Version                         int
	Inputs                          []recordInput
}

// refNames is, for each reference type a page needs, the records of that
// type by id with the name the page shows for each.
type refNames map[string]map[string]string

// refTypesOf is the reference types the kinds' fields point at.
func refTypesOf(kinds ...coreclient.RecordKind) []string {
	var out []string
	for _, k := range kinds {
		for _, f := range k.Fields {
			if f.Type == "ref" && !slicesContains(out, f.RefType) {
				out = append(out, f.RefType)
			}
		}
	}
	return out
}

func slicesContains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// lookupNames loads the names of the reference types listed: customers
// from the customers list, and "<module>.<kind>" from that record
// module's list, named by its listed fields. A type the server does not
// answer is left out, and its fields take an id.
func (h *liveHandler) lookupNames(ctx context.Context, types []string) refNames {
	out := refNames{}
	api, _ := h.api.(recordsAPI)
	for _, typ := range types {
		if typ == "customer" {
			cl, ok := h.api.(clientsLister)
			if !ok {
				continue
			}
			list, err := cl.Clients(ctx)
			if err != nil {
				continue
			}
			m := map[string]string{}
			for _, c := range list {
				m[c.ID] = c.DisplayName
			}
			out[typ] = m
			continue
		}
		mod, kind, ok := strings.Cut(typ, ".")
		if !ok || api == nil || !recordNameRE.MatchString(mod) || !recordNameRE.MatchString(kind) {
			continue
		}
		schema, err := api.RecordSchema(ctx, mod)
		if err != nil {
			continue
		}
		k, ok := schema.Kind(kind)
		if !ok {
			continue
		}
		recs, err := api.Records(ctx, mod, kind, coreclient.RecordQuery{})
		if err != nil {
			continue
		}
		cols := listColumns(k)
		m := map[string]string{}
		for _, rec := range recs {
			var parts []string
			for _, f := range cols {
				if f.Type == "ref" {
					continue
				}
				if v := rec.Fields[f.Key]; v != "" {
					parts = append(parts, v)
				}
			}
			m[rec.ID] = strings.Join(parts, " ")
		}
		out[typ] = m
	}
	return out
}

// refCell reads a report cell that names a record ("@ref:<type>:<id>").
func refCell(cell string) (typ, id string, ok bool) {
	rest, ok := strings.CutPrefix(cell, "@ref:")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(rest, ":")
	if i < 1 || !recordIDRE.MatchString(rest[i+1:]) {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

func (h *liveHandler) formFor(k coreclient.RecordKind, values map[string]string, names refNames) []recordInput {
	var out []recordInput
	for _, f := range k.Fields {
		in := recordInput{Key: f.Key, Label: f.Label, Hint: f.Hint, Value: values[f.Key], Required: f.Required, Kind: f.Type}
		switch f.Type {
		case "text":
			in.MaxLen = int(f.Max)
			if in.MaxLen <= 0 {
				in.MaxLen = 200
			}
		case "longtext":
			in.MaxLen = int(f.Max)
			if in.MaxLen <= 0 {
				in.MaxLen = 4000
			}
		case "int":
			in.Kind, in.Min, in.Max = "number", strconv.FormatInt(f.Min, 10), strconv.FormatInt(f.Max, 10)
		case "choice":
			in.Kind = "select"
			for _, c := range f.Choices {
				in.Options = append(in.Options, recordOption{Value: c, Label: c, Selected: c == in.Value})
			}
		case "ref":
			in.Kind = "select"
			if names[f.RefType] == nil {
				in.Kind = "text"
				in.MaxLen = 36
				in.Hint = "The record's id."
				break
			}
			var opts []recordOption
			for id, n := range names[f.RefType] {
				opts = append(opts, recordOption{Value: id, Label: n, Selected: id == in.Value})
			}
			sort.Slice(opts, func(i, j int) bool { return opts[i].Label < opts[j].Label })
			// A record this role may not name keeps its reference: it is offered
			// as it is, so an edit posts it back unchanged and the server does
			// not check it again (a technician editing a customer's unit).
			if _, named := names[f.RefType][in.Value]; in.Value != "" && !named {
				opts = append([]recordOption{{Value: in.Value, Label: "(not shown)", Selected: true}}, opts...)
			}
			in.Options = opts
		}
		out = append(out, in)
	}
	return out
}

// display is a field's value as a page shows it.
func display(f coreclient.RecordField, v string, names refNames) string {
	switch f.Type {
	case "bool":
		if v == "yes" {
			return "Yes"
		}
		return ""
	case "ref":
		if n, ok := names[f.RefType][v]; ok {
			return n
		}
		// A record this role may not open (a customer, to a technician) is
		// never named by its id.
		if v != "" {
			return "(not shown)"
		}
	}
	return v
}

// recordRow is one record in a table.
type recordRow struct {
	ID, Href, Status string
	Cells            []string
}

// recordTable is a kind's records as a table, with its form.
type recordTable struct {
	Kind, Label, Plural string
	Columns             []string
	Rows                []recordRow
	ShowStatus          bool
	Form                *recordForm
}

func listColumns(k coreclient.RecordKind) []coreclient.RecordField {
	var cols []coreclient.RecordField
	for _, f := range k.Fields {
		if f.List {
			cols = append(cols, f)
		}
	}
	if len(cols) == 0 {
		for i, f := range k.Fields {
			if i < 3 && f.Type != "longtext" {
				cols = append(cols, f)
			}
		}
	}
	return cols
}

func tableOf(pg recordPage, k coreclient.RecordKind, recs []coreclient.Record, names refNames) recordTable {
	t := recordTable{Kind: k.Name, Label: k.Label, Plural: k.Plural, ShowStatus: len(k.Statuses) > 1}
	cols := listColumns(k)
	for _, f := range cols {
		t.Columns = append(t.Columns, f.Label)
	}
	for _, rec := range recs {
		row := recordRow{ID: rec.ID, Href: pg.Base + "/rec/" + rec.ID, Status: humanStatus(rec.Status)}
		for _, f := range cols {
			row.Cells = append(row.Cells, display(f, rec.Fields[f.Key], names))
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

type recordListView struct {
	Page        recordPage
	Tabs        []recordTab
	Table       recordTable
	Search      string
	Status      string
	Statuses    []recordOption
	CanWrite    bool
	SearchShown bool
}

func (h *liveHandler) recordListPage(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, kind, errMsg string, form map[string]string) {
	_, me := h.state()
	k, ok := pg.Schema.Kind(kind)
	if !ok || k.Parent != "" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	q := r.URL.Query()
	search, status := strings.TrimSpace(q.Get("q")), q.Get("status")
	if len([]rune(search)) > 100 {
		search = string([]rune(search)[:100])
	}
	if status != "" && !recordKeyRE.MatchString(status) {
		status = ""
	}
	recs, err := api.Records(r.Context(), pg.Module, kind, coreclient.RecordQuery{Search: search, Status: status})
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: pg.Label, Me: me, Nav: pg.Module, Error: recordFriendly(err)})
		return
	}
	names := h.lookupNames(r.Context(), refTypesOf(k))
	v := recordListView{Page: pg, Tabs: pg.tabs("k/" + kind), Table: tableOf(pg, k, recs, names), Search: search, Status: status,
		CanWrite: k.Write, SearchShown: true}
	if len(k.Statuses) > 1 {
		v.Statuses = append(v.Statuses, recordOption{Value: "", Label: "Any status", Selected: status == ""})
		for _, s := range k.Statuses {
			v.Statuses = append(v.Statuses, recordOption{Value: s, Label: humanStatus(s), Selected: s == status})
		}
	}
	if k.Write {
		v.Table.Form = &recordForm{Action: pg.Base + "/k/" + kind, Submit: "Save " + strings.ToLower(k.Label), Title: "New " + strings.ToLower(k.Label),
			Inputs: h.formFor(k, form, names)}
	}
	h.render(w, r, "records", pageView{Title: k.Plural, Me: me, Nav: pg.Module, Error: errMsg, Notice: recordNotices[q.Get("notice")], Data: v})
}

// formValues reads a kind's fields from a posted form ("f_<key>").
func formValues(r *http.Request, k coreclient.RecordKind) map[string]string {
	out := map[string]string{}
	for _, f := range k.Fields {
		v := r.FormValue("f_" + f.Key)
		if f.Type == "bool" {
			if v != "" {
				v = "yes"
			}
		}
		if strings.TrimSpace(v) != "" {
			out[f.Key] = v
		}
	}
	return out
}

func (h *liveHandler) recordCreate(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, kind string) {
	k, ok := pg.Schema.Kind(kind)
	if !ok || !k.Write {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	parent := r.FormValue("parent")
	if parent != "" && !recordIDRE.MatchString(parent) {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	fields := formValues(r, k)
	rec, err := api.CreateRecord(r.Context(), pg.Module, kind, parent, fields)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if parent != "" {
			h.recordDetailPage(w, r, api, pg, parent, recordFriendly(err), &childForm{kind: kind, values: fields})
			return
		}
		h.recordListPage(w, r, api, pg, kind, recordFriendly(err), fields)
		return
	}
	if parent != "" {
		redirect(w, pg.Base+"/rec/"+parent+"?notice=added")
		return
	}
	redirect(w, pg.Base+"/rec/"+rec.ID+"?notice=saved")
}

// childForm carries a refused child form back to the record's page.
type childForm struct {
	kind   string
	values map[string]string
}

type recordFieldView struct {
	Label, Value string
	Long         bool
}

type recordMoveView struct {
	Status, Label string
}

type recordDetailView struct {
	Page     recordPage
	Tabs     []recordTab
	Kind     coreclient.RecordKind
	Record   coreclient.Record
	Status   string
	Fields   []recordFieldView
	Moves    []recordMoveView
	Edit     *recordForm
	Children []recordTable
	Back     string
	BackText string
}

func (h *liveHandler) recordDetailPage(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, id, errMsg string, child *childForm) {
	_, me := h.state()
	if !recordIDRE.MatchString(id) {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	d, err := api.GetRecord(r.Context(), pg.Module, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: pg.Label, Me: me, Nav: pg.Module, Error: recordFriendly(err)})
		return
	}
	k, ok := pg.Schema.Kind(d.Record.Kind)
	if !ok {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	var kinds []coreclient.RecordKind
	kinds = append(kinds, k)
	for _, ck := range pg.Schema.Kinds {
		if ck.Parent == k.Name {
			kinds = append(kinds, ck)
		}
	}
	names := h.lookupNames(r.Context(), refTypesOf(kinds...))
	v := recordDetailView{Page: pg, Tabs: pg.tabs("k/" + rootKind(pg.Schema, k).Name), Kind: k, Record: d.Record, Status: humanStatus(d.Record.Status)}
	if d.Record.ParentID != "" {
		pk, _ := pg.Schema.Kind(k.Parent)
		v.Back, v.BackText = pg.Base+"/rec/"+d.Record.ParentID, "Back to the "+strings.ToLower(pk.Label)
	} else {
		v.Back, v.BackText = pg.Base+"/k/"+k.Name, "All "+strings.ToLower(k.Plural)
	}
	for _, f := range k.Fields {
		if val := display(f, d.Record.Fields[f.Key], names); val != "" {
			v.Fields = append(v.Fields, recordFieldView{Label: f.Label, Value: val, Long: f.Type == "longtext"})
		}
	}
	if k.Write {
		for _, to := range k.Moves[d.Record.Status] {
			v.Moves = append(v.Moves, recordMoveView{Status: to, Label: "Mark " + humanStatus(to)})
		}
		if !k.AppendOnly {
			v.Edit = &recordForm{Action: pg.Base + "/rec/" + id, Submit: "Save changes", Title: "Change this " + strings.ToLower(k.Label),
				Version: d.Record.Version, Inputs: h.formFor(k, d.Record.Fields, names)}
		}
	}
	for _, ck := range kinds[1:] {
		t := tableOf(pg, ck, d.Children[ck.Name], names)
		if ck.Write {
			var vals map[string]string
			if child != nil && child.kind == ck.Name {
				vals = child.values
			}
			t.Form = &recordForm{Action: pg.Base + "/k/" + ck.Name, ParentID: id, Submit: "Add " + strings.ToLower(ck.Label),
				Title: "Add " + strings.ToLower(ck.Label), Inputs: h.formFor(ck, vals, names)}
		}
		v.Children = append(v.Children, t)
	}
	title := k.Label
	if len(v.Fields) > 0 {
		title = k.Label + ": " + v.Fields[0].Value
	}
	h.render(w, r, "record", pageView{Title: title, Me: me, Nav: pg.Module, Error: errMsg, Notice: recordNotices[r.URL.Query().Get("notice")], Data: v})
}

// rootKind is the top-level kind above k.
func rootKind(s coreclient.RecordSchema, k coreclient.RecordKind) coreclient.RecordKind {
	for i := 0; i < 8 && k.Parent != ""; i++ {
		p, ok := s.Kind(k.Parent)
		if !ok {
			break
		}
		k = p
	}
	return k
}

func (h *liveHandler) recordUpdate(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, id string) {
	version, err := strconv.Atoi(r.FormValue("version"))
	kind := r.FormValue("kind")
	k, ok := pg.Schema.Kind(kind)
	if !recordIDRE.MatchString(id) || err != nil || version < 1 || !ok || !k.Write || k.AppendOnly {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if _, err := api.UpdateRecord(r.Context(), pg.Module, id, version, formValues(r, k)); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.recordDetailPage(w, r, api, pg, id, recordFriendly(err), nil)
		return
	}
	redirect(w, pg.Base+"/rec/"+id+"?notice=saved")
}

func (h *liveHandler) recordMove(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, id string) {
	version, err := strconv.Atoi(r.FormValue("version"))
	status := r.FormValue("status")
	if !recordIDRE.MatchString(id) || err != nil || version < 1 || !recordKeyRE.MatchString(status) {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if _, err := api.MoveRecord(r.Context(), pg.Module, id, version, status); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.recordDetailPage(w, r, api, pg, id, recordFriendly(err), nil)
		return
	}
	redirect(w, pg.Base+"/rec/"+id+"?notice=moved")
}

type recordReportView struct {
	Page  recordPage
	Tabs  []recordTab
	Hint  string
	Table coreclient.RecordTable
	Rows  []recordReportRow
}

type recordReportRow struct {
	Href  string
	Cells []string
}

func (h *liveHandler) recordReportPage(w http.ResponseWriter, r *http.Request, api recordsAPI, pg recordPage, key string) {
	_, me := h.state()
	var view *coreclient.RecordView
	for i := range pg.Schema.Views {
		if pg.Schema.Views[i].Key == key {
			view = &pg.Schema.Views[i]
		}
	}
	if view == nil {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	t, err := api.RecordReport(r.Context(), pg.Module, key)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: view.Label, Me: me, Nav: pg.Module, Error: recordFriendly(err)})
		return
	}
	v := recordReportView{Page: pg, Tabs: pg.tabs("report/" + key), Hint: view.Hint, Table: t}
	var types []string
	for _, row := range t.Rows {
		for _, c := range row {
			if typ, _, ok := refCell(c); ok && !slicesContains(types, typ) {
				types = append(types, typ)
			}
		}
	}
	names := h.lookupNames(r.Context(), types)
	for i, row := range t.Rows {
		cells := make([]string, len(row))
		for j, c := range row {
			cells[j] = c
			if typ, id, ok := refCell(c); ok {
				cells[j] = names[typ][id]
				if cells[j] == "" {
					cells[j] = "(not shown)"
				}
			}
		}
		rr := recordReportRow{Cells: cells}
		if i < len(t.IDs) && recordIDRE.MatchString(t.IDs[i]) {
			rr.Href = pg.Base + "/rec/" + t.IDs[i]
		}
		v.Rows = append(v.Rows, rr)
	}
	title := t.Title
	if title == "" {
		title = view.Label
	}
	h.render(w, r, "recordreport", pageView{Title: title, Me: me, Nav: pg.Module, Data: v})
}

const recordTabsTmpl = `{{define "rtabs"}}<p class="crumbs">{{range $i, $t := .}}{{if $i}} · {{end}}{{if $t.Current}}<b>{{$t.Label}}</b>{{else}}<a href="{{$t.Href}}">{{$t.Label}}</a>{{end}}{{end}}</p>{{end}}`

const recordFormTmpl = `{{define "rform"}}<form class="record" method="post" action="{{.Action}}">
{{if .ParentID}}<input type="hidden" name="parent" value="{{.ParentID}}">{{end}}{{if .Version}}<input type="hidden" name="version" value="{{.Version}}">{{end}}
{{range .Inputs}}<label{{if eq .Kind "longtext"}} class="span2"{{end}}>{{.Label}}{{if .Required}} *{{end}}
{{if eq .Kind "longtext"}}<textarea name="f_{{.Key}}" maxlength="{{.MaxLen}}" rows="3"{{if .Required}} required{{end}}>{{.Value}}</textarea>
{{else if eq .Kind "select"}}<select name="f_{{.Key}}"{{if .Required}} required{{end}}><option value="">Pick one</option>{{range .Options}}<option value="{{.Value}}"{{if .Selected}} selected{{end}}>{{.Label}}</option>{{end}}</select>
{{else if eq .Kind "bool"}}<input type="checkbox" name="f_{{.Key}}" value="yes"{{if eq .Value "yes"}} checked{{end}}>
{{else if eq .Kind "date"}}<input type="date" name="f_{{.Key}}" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else if eq .Kind "number"}}<input type="number" name="f_{{.Key}}" min="{{.Min}}" max="{{.Max}}" step="1" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else if eq .Kind "money"}}<input name="f_{{.Key}}" inputmode="decimal" pattern="\d{1,9}(\.\d{1,2})?" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else}}<input name="f_{{.Key}}" maxlength="{{.MaxLen}}" value="{{.Value}}"{{if .Required}} required{{end}}>{{end}}
{{if .Hint}}<small class="hint">{{.Hint}}</small>{{end}}</label>
{{end}}<p><button type="submit">{{.Submit}}</button></p></form>{{end}}`

const recordTableTmpl = `{{define "rtable"}}{{if .Rows}}<table><thead><tr>{{range .Columns}}<th>{{.}}</th>{{end}}{{if .ShowStatus}}<th>Status</th>{{end}}<th></th></tr></thead><tbody>
{{range .Rows}}<tr>{{range .Cells}}<td>{{.}}</td>{{end}}{{if $.ShowStatus}}<td><span class="pill">{{.Status}}</span></td>{{end}}<td><a href="{{.Href}}">Open</a></td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No {{.Plural}} yet.</p>{{end}}{{end}}`

func init() {
	parts := recordTabsTmpl + recordFormTmpl + recordTableTmpl
	livePages["records"] = `{{define "content"}}{{$d := .Data}}<h1>{{$d.Page.Label}}</h1>{{template "rtabs" $d.Tabs}}
<section class="panel"><h2>{{$d.Table.Plural}}</h2>
<form class="inline" method="get" action="{{$d.Page.Base}}/k/{{$d.Table.Kind}}"><input name="q" maxlength="100" value="{{$d.Search}}" placeholder="Search">
{{if $d.Statuses}}<select name="status">{{range $d.Statuses}}<option value="{{.Value}}"{{if .Selected}} selected{{end}}>{{.Label}}</option>{{end}}</select>{{end}}
<button type="submit" class="quiet">Find</button></form>
{{template "rtable" $d.Table}}</section>
{{if $d.Table.Form}}<section class="panel"><h2>{{$d.Table.Form.Title}}</h2>{{template "rform" $d.Table.Form}}</section>{{end}}{{end}}` + parts
	livePages["record"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="{{$d.Back}}">{{$d.BackText}}</a></div>
<h1>{{$d.Kind.Label}}</h1>{{if gt (len $d.Kind.Statuses) 1}}<p><span class="pill">{{$d.Status}}</span></p>{{end}}
<section class="panel"><dl>{{range $d.Fields}}<dt>{{.Label}}</dt><dd>{{if .Long}}<pre class="note">{{.Value}}</pre>{{else}}{{.Value}}{{end}}</dd>{{end}}</dl>
<p class="hint">Saved {{stamp $d.Record.CreatedAt}}{{if gt $d.Record.Version 1}}, changed {{stamp $d.Record.UpdatedAt}}{{end}}.</p>
{{range $d.Moves}}<form class="inline" method="post" action="{{$d.Page.Base}}/rec/{{$d.Record.ID}}/move"><input type="hidden" name="version" value="{{$d.Record.Version}}"><input type="hidden" name="status" value="{{.Status}}"><button type="submit" class="quiet">{{.Label}}</button></form>{{end}}
</section>
{{range $d.Children}}<section class="panel"><h2>{{.Plural}}</h2>{{template "rtable" .}}{{if .Form}}<details><summary>{{.Form.Title}}</summary>{{template "rform" .Form}}</details>{{end}}</section>{{end}}
{{if $d.Edit}}<section class="panel"><details><summary>{{$d.Edit.Title}}</summary>{{template "rformedit" $d}}</details></section>{{end}}{{end}}` + parts +
		`{{define "rformedit"}}<form class="record" method="post" action="{{.Edit.Action}}"><input type="hidden" name="kind" value="{{.Kind.Name}}"><input type="hidden" name="version" value="{{.Edit.Version}}">
{{range .Edit.Inputs}}<label{{if eq .Kind "longtext"}} class="span2"{{end}}>{{.Label}}{{if .Required}} *{{end}}
{{if eq .Kind "longtext"}}<textarea name="f_{{.Key}}" maxlength="{{.MaxLen}}" rows="3"{{if .Required}} required{{end}}>{{.Value}}</textarea>
{{else if eq .Kind "select"}}<select name="f_{{.Key}}"{{if .Required}} required{{end}}><option value="">Pick one</option>{{range .Options}}<option value="{{.Value}}"{{if .Selected}} selected{{end}}>{{.Label}}</option>{{end}}</select>
{{else if eq .Kind "bool"}}<input type="checkbox" name="f_{{.Key}}" value="yes"{{if eq .Value "yes"}} checked{{end}}>
{{else if eq .Kind "date"}}<input type="date" name="f_{{.Key}}" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else if eq .Kind "number"}}<input type="number" name="f_{{.Key}}" min="{{.Min}}" max="{{.Max}}" step="1" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else if eq .Kind "money"}}<input name="f_{{.Key}}" inputmode="decimal" pattern="\d{1,9}(\.\d{1,2})?" value="{{.Value}}"{{if .Required}} required{{end}}>
{{else}}<input name="f_{{.Key}}" maxlength="{{.MaxLen}}" value="{{.Value}}"{{if .Required}} required{{end}}>{{end}}
{{if .Hint}}<small class="hint">{{.Hint}}</small>{{end}}</label>
{{end}}<p><button type="submit">{{.Edit.Submit}}</button></p></form>{{end}}`
	livePages["recordreport"] = `{{define "content"}}{{$d := .Data}}<h1>{{$d.Page.Label}}</h1>{{template "rtabs" $d.Tabs}}
<section class="panel"><h2>{{$d.Table.Title}}</h2>{{if $d.Hint}}<p class="hint">{{$d.Hint}}</p>{{end}}{{if $d.Table.Note}}<p class="hint">{{$d.Table.Note}}</p>{{end}}
{{if $d.Rows}}<table><thead><tr>{{range $d.Table.Columns}}<th>{{.}}</th>{{end}}<th></th></tr></thead><tbody>
{{range $d.Rows}}<tr>{{range .Cells}}<td>{{.}}</td>{{end}}<td>{{if .Href}}<a href="{{.Href}}">Open</a>{{end}}</td></tr>{{end}}
</tbody></table>{{else}}<p class="empty">Nothing to show.</p>{{end}}</section>{{end}}` + recordTabsTmpl
}
