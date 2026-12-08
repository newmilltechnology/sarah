package recordkit

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
)

// Audit actions and outcomes. Events carry ids only.
const (
	ActCreate  = ".create"
	ActUpdate  = ".update"
	ActMove    = ".move"
	ActView    = ".view"
	ActList    = ".list"
	ActReport  = ".report"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

// MaxSearch is the longest search text.
const MaxSearch = 100

// Deps is what a Service needs.
type Deps struct {
	Spec     Spec
	Store    Store
	Writer   *audit.Writer
	FieldKey []byte // 32 bytes
	// RefOK checks a Ref field's record for the actor, by its documents
	// owner type; nil means a build where records take no reference.
	RefOK func(ctx context.Context, a authz.Actor, refType, refID string) error
	// Loc is the business's time zone; nil is UTC.
	Loc  func(ctx context.Context, tenantID string) (*time.Location, error)
	Now  func() time.Time
	Kick func(tenantID string)
}

// Service checks permission on and audits every read and write.
type Service struct{ d Deps }

// New returns a Service for a valid Spec.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || len(d.FieldKey) != 32 || d.Now == nil {
		return nil, errors.New("recordkit: incomplete deps")
	}
	if err := d.Spec.Validate(); err != nil {
		return nil, err
	}
	return &Service{d: d}, nil
}

// Spec is the service's module.
func (s *Service) Spec() Spec { return s.d.Spec }

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled
}

func (s *Service) mayRead(a authz.Actor, k Kind) bool {
	if !signedIn(a) {
		return false
	}
	if k.Read != nil {
		return k.Read(a.Role)
	}
	return s.d.Spec.Read(a.Role)
}

func (s *Service) mayWrite(a authz.Actor, k Kind) bool {
	if !signedIn(a) {
		return false
	}
	if k.Write != nil {
		return k.Write(a.Role)
	}
	return s.d.Spec.Write(a.Role)
}

func (s *Service) mayView(a authz.Actor, v View) bool {
	if !signedIn(a) {
		return false
	}
	if v.Read != nil {
		return v.Read(a.Role)
	}
	return s.d.Spec.Read(a.Role)
}

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) today(ctx context.Context, tenantID string) string {
	loc := time.UTC
	if s.d.Loc != nil {
		if l, err := s.d.Loc(ctx, tenantID); err == nil && l != nil {
			loc = l
		}
	}
	return s.d.Now().In(loc).Format(dateLayout)
}

func (s *Service) object(kind string) string { return s.d.Spec.Module + "." + kind }

func (s *Service) event(a authz.Actor, object, act, objectID, outcome string) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: object + act, ObjectType: object,
		ObjectID: objectID, Outcome: outcome, Source: s.d.Spec.Module, At: s.now()}
}

func (s *Service) record(ctx context.Context, a authz.Actor, object, act, objectID, outcome string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrInternal
	}
	ev := s.event(a, object, act, objectID, outcome)
	if !ids.IsUUID(a.UserID) {
		ev.ActorUserID = ""
	}
	if err := s.d.Writer.Record(ctx, ev); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) refuse(ctx context.Context, a authz.Actor, object, objectID string, cause error) error {
	if !ids.IsUUID(a.TenantID) {
		return cause
	}
	if err := s.record(ctx, a, object, ActRefused, objectID, OutcomeDenied); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// write runs a store write with its audit event; a rule's refusal or a
// conflict comes back as it is, any other failure as internal.
func (s *Service) write(ctx context.Context, a authz.Actor, object, act, objectID string, fn func(audit.Event) error) error {
	if err := fn(s.event(a, object, act, objectID, OutcomeAllowed)); err != nil {
		_ = s.record(ctx, a, object, act, objectID, OutcomeError)
		for _, known := range []error{ErrConflict, ErrNotFound, ErrInvalid, ErrForbidden} {
			if errors.Is(err, known) {
				return known
			}
		}
		return ErrInternal
	}
	if s.d.Kick != nil {
		s.d.Kick(a.TenantID)
	}
	return nil
}

func (s *Service) aad(tenantID, id string) []byte {
	return []byte(s.d.Spec.Module + ".record:" + tenantID + ":" + id)
}

// plainKeys are a kind's fields kept in plain columns.
func plainKeys(k Kind) map[string]bool {
	out := map[string]bool{}
	for _, key := range []string{k.DayField, k.EndField, k.QtyField} {
		if key != "" {
			out[key] = true
		}
	}
	if f, ok := refField(k); ok {
		out[f.Key] = true
	}
	return out
}

func refField(k Kind) (Field, bool) {
	for _, f := range k.Fields {
		if f.Type == Ref {
			return f, true
		}
	}
	return Field{}, false
}

// rowOf builds the stored row of a record's fields: the plain ones in
// their columns, the rest sealed.
func (s *Service) rowOf(k Kind, r Row, fields map[string]string) (Row, error) {
	plain := plainKeys(k)
	sealed := map[string]string{}
	for key, v := range fields {
		if !plain[key] {
			sealed[key] = v
		}
	}
	r.Day, r.DayEnd, r.Qty, r.RefType, r.RefID = "", "", 0, "", ""
	if k.DayField != "" {
		r.Day = fields[k.DayField]
	}
	if k.EndField != "" {
		r.DayEnd = fields[k.EndField]
	}
	if k.QtyField != "" {
		r.Qty, _ = strconv.ParseInt(fields[k.QtyField], 10, 64)
	}
	if f, ok := refField(k); ok && fields[f.Key] != "" {
		r.RefType, r.RefID = f.RefType, fields[f.Key]
	}
	b, err := json.Marshal(sealed)
	if err != nil {
		return Row{}, ErrInternal
	}
	r.Sealed, err = fieldcrypt.Seal(s.d.FieldKey, b, s.aad(r.TenantID, r.ID))
	if err != nil {
		return Row{}, ErrInternal
	}
	return r, nil
}

// recordOf opens a stored row.
func (s *Service) recordOf(r Row) (Record, error) {
	k, ok := s.d.Spec.Kind(r.Kind)
	if !ok {
		return Record{}, ErrInternal
	}
	b, err := fieldcrypt.Open(s.d.FieldKey, r.Sealed, s.aad(r.TenantID, r.ID))
	if err != nil {
		return Record{}, ErrInternal
	}
	fields := map[string]string{}
	if err := json.Unmarshal(b, &fields); err != nil {
		return Record{}, ErrInternal
	}
	if k.DayField != "" && r.Day != "" {
		fields[k.DayField] = r.Day
	}
	if k.EndField != "" && r.DayEnd != "" {
		fields[k.EndField] = r.DayEnd
	}
	if k.QtyField != "" {
		if f, _ := k.field(k.QtyField); r.Qty != 0 || f.Required {
			fields[k.QtyField] = strconv.FormatInt(r.Qty, 10)
		}
	}
	if f, ok := refField(k); ok && r.RefID != "" {
		fields[f.Key] = r.RefID
	}
	return Record{ID: r.ID, Kind: r.Kind, ParentID: r.ParentID, RefType: r.RefType, RefID: r.RefID, Status: r.Status, Fields: fields,
		Version: r.Version, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, nil
}

func (s *Service) recordsOf(rows []Row) ([]Record, error) {
	out := make([]Record, 0, len(rows))
	for _, r := range rows {
		rec, err := s.recordOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// guard is the store guard that runs a kind's rule on the scope's records.
//
// A change to a record whose kind has child kinds takes the children's
// locks too, even when its own kind has no rule, whenever a child kind
// has one: a child's rule reads the parent under its lock, so the
// parent's change and the child's write never pass each other.
func (s *Service) guard(ctx context.Context, a authz.Actor, k Kind, next Record, old *Record) (*Guard, error) {
	var kids []ChildScope
	ruledKid := false
	if old != nil {
		for _, c := range s.d.Spec.Kinds {
			if c.Parent == k.Name {
				kids = append(kids, ChildScope{Kind: c.Name, All: c.GuardAll})
				ruledKid = ruledKid || c.Rule != nil
			}
		}
	}
	if k.Rule == nil && !ruledKid {
		return nil, nil
	}
	today := ""
	if k.Rule != nil {
		today = s.today(ctx, a.TenantID)
	}
	g := &Guard{Kind: k.Name, ParentID: next.ParentID, All: k.GuardAll || k.Parent == "", ID: next.ID, Children: kids}
	g.Check = func(sc Scope) error {
		if k.Rule == nil {
			return nil
		}
		sib, err := s.recordsOf(sc.Siblings)
		if err != nil {
			return err
		}
		out := sib[:0]
		for _, r := range sib {
			if r.ID != next.ID {
				out = append(out, r)
			}
		}
		var parent *Record
		if next.ParentID != "" {
			if sc.Parent == nil {
				return ErrInternal
			}
			p, err := s.recordOf(*sc.Parent)
			if err != nil {
				return err
			}
			parent = &p
		}
		var children []Record
		if old != nil {
			if children, err = s.recordsOf(sc.Children); err != nil {
				return err
			}
		}
		return k.Rule(ctx, Check{Actor: a, New: next, Old: old, Siblings: out, Parent: parent, Children: children, Today: today})
	}
	return g, nil
}

// checkRef checks a Ref field's record for the actor.
func (s *Service) checkRef(ctx context.Context, a authz.Actor, k Kind, fields map[string]string) error {
	f, ok := refField(k)
	if !ok || fields[f.Key] == "" {
		return nil
	}
	if s.d.RefOK == nil || s.d.RefOK(ctx, a, f.RefType, fields[f.Key]) != nil {
		return ErrInvalid
	}
	return nil
}

// Create saves a new record of kind, under parentID when the kind has a
// parent.
func (s *Service) Create(ctx context.Context, a authz.Actor, kind, parentID string, fields map[string]string) (Record, error) {
	k, ok := s.d.Spec.Kind(kind)
	if !ok {
		return Record{}, ErrNotFound
	}
	if !s.mayWrite(a, k) {
		return Record{}, s.refuse(ctx, a, s.object(kind), "", ErrForbidden)
	}
	if (k.Parent == "") != (parentID == "") {
		return Record{}, ErrInvalid
	}
	if k.Parent != "" {
		pk, _ := s.d.Spec.Kind(k.Parent)
		if !ids.IsUUID(parentID) {
			return Record{}, ErrInvalid
		}
		p, err := s.d.Store.Get(ctx, a.TenantID, parentID)
		if err != nil || p.Kind != k.Parent || !s.mayRead(a, pk) {
			return Record{}, ErrInvalid
		}
	}
	norm, ok := k.Normalize(fields)
	if !ok {
		return Record{}, ErrInvalid
	}
	if err := s.checkRef(ctx, a, k, norm); err != nil {
		return Record{}, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return Record{}, ErrInternal
	}
	now := s.now()
	row := Row{ID: id, TenantID: a.TenantID, Kind: kind, ParentID: parentID, Status: k.statuses()[0], Version: 1,
		CreatedBy: a.UserID, CreatedAt: now, UpdatedAt: now}
	if row, err = s.rowOf(k, row, norm); err != nil {
		return Record{}, err
	}
	rec, err := s.recordOf(row)
	if err != nil {
		return Record{}, err
	}
	g, err := s.guard(ctx, a, k, rec, nil)
	if err != nil {
		return Record{}, err
	}
	if err := s.write(ctx, a, s.object(kind), ActCreate, id, func(e audit.Event) error { return s.d.Store.Insert(ctx, row, e, g) }); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// load reads a record the actor may read; hidden or missing is not found.
func (s *Service) load(ctx context.Context, a authz.Actor, id string) (Kind, Row, error) {
	if !signedIn(a) {
		return Kind{}, Row{}, s.refuse(ctx, a, s.d.Spec.Module+".record", "", ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return Kind{}, Row{}, ErrNotFound
	}
	r, err := s.d.Store.Get(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) {
		return Kind{}, Row{}, ErrNotFound
	}
	if err != nil {
		return Kind{}, Row{}, ErrInternal
	}
	k, ok := s.d.Spec.Kind(r.Kind)
	if !ok {
		return Kind{}, Row{}, ErrInternal
	}
	if !s.mayRead(a, k) {
		return Kind{}, Row{}, s.refuse(ctx, a, s.object(r.Kind), id, ErrNotFound)
	}
	return k, r, nil
}

// Update replaces an editable record's fields. version is the one last read.
func (s *Service) Update(ctx context.Context, a authz.Actor, id string, version int, fields map[string]string) (Record, error) {
	k, r, err := s.load(ctx, a, id)
	if err != nil {
		return Record{}, err
	}
	if !s.mayWrite(a, k) {
		return Record{}, s.refuse(ctx, a, s.object(k.Name), id, ErrForbidden)
	}
	if k.AppendOnly || version != r.Version {
		return Record{}, ErrConflict
	}
	norm, ok := k.Normalize(fields)
	if !ok {
		return Record{}, ErrInvalid
	}
	old, err := s.recordOf(r)
	if err != nil {
		return Record{}, err
	}
	// A reference is checked when it changes: the record was already
	// allowed, and a role that may edit it but not open the record it
	// points at (a technician and the customer) can still edit the rest.
	if f, ok := refField(k); ok && norm[f.Key] != old.Fields[f.Key] {
		if err := s.checkRef(ctx, a, k, norm); err != nil {
			return Record{}, err
		}
	}
	r.Version, r.UpdatedAt = r.Version+1, s.now()
	if r, err = s.rowOf(k, r, norm); err != nil {
		return Record{}, err
	}
	rec, err := s.recordOf(r)
	if err != nil {
		return Record{}, err
	}
	g, err := s.guard(ctx, a, k, rec, &old)
	if err != nil {
		return Record{}, err
	}
	if err := s.write(ctx, a, s.object(k.Name), ActUpdate, id, func(e audit.Event) error { return s.d.Store.Update(ctx, r, e, g) }); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// Move changes a record's status, when its kind allows that move.
func (s *Service) Move(ctx context.Context, a authz.Actor, id string, version int, status string) (Record, error) {
	k, r, err := s.load(ctx, a, id)
	if err != nil {
		return Record{}, err
	}
	if !s.mayWrite(a, k) {
		return Record{}, s.refuse(ctx, a, s.object(k.Name), id, ErrForbidden)
	}
	allowed := false
	for _, to := range k.Moves[r.Status] {
		allowed = allowed || to == status
	}
	if !allowed || version != r.Version {
		return Record{}, ErrConflict
	}
	old, err := s.recordOf(r)
	if err != nil {
		return Record{}, err
	}
	r.Status, r.Version, r.UpdatedAt = status, r.Version+1, s.now()
	rec, err := s.recordOf(r)
	if err != nil {
		return Record{}, err
	}
	g, err := s.guard(ctx, a, k, rec, &old)
	if err != nil {
		return Record{}, err
	}
	if err := s.write(ctx, a, s.object(k.Name), ActMove, id, func(e audit.Event) error { return s.d.Store.Update(ctx, r, e, g) }); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// Detail is one record with the records of each child kind under it that
// the actor may read.
type Detail struct {
	Record   Record              `json:"record"`
	Children map[string][]Record `json:"children"`
}

// Get reads one record and its children.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (Detail, error) {
	k, r, err := s.load(ctx, a, id)
	if err != nil {
		return Detail{}, err
	}
	rec, err := s.recordOf(r)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Record: rec, Children: map[string][]Record{}}
	for _, ck := range s.d.Spec.Kinds {
		if ck.Parent != k.Name || !s.mayRead(a, ck) {
			continue
		}
		rows, err := s.d.Store.List(ctx, a.TenantID, Query{Kind: ck.Name, ParentID: id})
		if err != nil {
			return Detail{}, ErrInternal
		}
		recs, err := s.recordsOf(rows)
		if err != nil {
			return Detail{}, err
		}
		order(ck, recs)
		d.Children[ck.Name] = recs
	}
	if err := s.record(ctx, a, s.object(k.Name), ActView, id, OutcomeAllowed); err != nil {
		return Detail{}, err
	}
	return d, nil
}

// ListQuery filters a list.
type ListQuery struct {
	ParentID string `json:"parent_id"`
	RefID    string `json:"ref_id"`
	Status   string `json:"status"`
	Search   string `json:"q"`
}

func order(k Kind, recs []Record) {
	if k.NewestFirst {
		for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
			recs[i], recs[j] = recs[j], recs[i]
		}
	}
}

// matches is whether any of a record's text values holds q, any case.
func matches(r Record, q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	for _, v := range r.Fields {
		if strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	return false
}

// List is a kind's records the query picks.
func (s *Service) List(ctx context.Context, a authz.Actor, kind string, q ListQuery) ([]Record, error) {
	k, ok := s.d.Spec.Kind(kind)
	if !ok {
		return nil, ErrNotFound
	}
	if !s.mayRead(a, k) {
		return nil, s.refuse(ctx, a, s.object(kind), "", ErrForbidden)
	}
	q.Search = strings.TrimSpace(q.Search)
	if (q.ParentID != "" && !ids.IsUUID(q.ParentID)) || (q.RefID != "" && !ids.IsUUID(q.RefID)) || len([]rune(q.Search)) > MaxSearch {
		return nil, ErrInvalid
	}
	sq := Query{Kind: kind, ParentID: q.ParentID}
	if q.RefID != "" {
		f, ok := refField(k)
		if !ok {
			return nil, ErrInvalid
		}
		sq.RefType, sq.RefID = f.RefType, q.RefID
	}
	rows, err := s.d.Store.List(ctx, a.TenantID, sq)
	if err != nil {
		return nil, ErrInternal
	}
	recs, err := s.recordsOf(rows)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, r := range recs {
		if (q.Status == "" || r.Status == q.Status) && matches(r, q.Search) {
			out = append(out, r)
		}
	}
	order(k, out)
	if err := s.record(ctx, a, s.object(kind), ActList, q.ParentID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Report builds one of the module's views.
func (s *Service) Report(ctx context.Context, a authz.Actor, key string) (Table, error) {
	var v View
	found := false
	for _, x := range s.d.Spec.Views {
		if x.Key == key {
			v, found = x, true
		}
	}
	object := s.d.Spec.Module + ".report"
	if !found {
		return Table{}, ErrNotFound
	}
	if !s.mayView(a, v) {
		return Table{}, s.refuse(ctx, a, object, "", ErrForbidden)
	}
	load := func(kind string) ([]Record, error) {
		k, ok := s.d.Spec.Kind(kind)
		if !ok || !s.mayRead(a, k) {
			return nil, ErrForbidden
		}
		// A view sees every record of the kind, never a page of them.
		rows, err := s.d.Store.List(ctx, a.TenantID, Query{Kind: kind, All: true})
		if err != nil {
			return nil, ErrInternal
		}
		return s.recordsOf(rows)
	}
	t, err := v.Build(ctx, ViewInput{Today: s.today(ctx, a.TenantID), Now: s.d.Now(), Load: load})
	if errors.Is(err, ErrForbidden) {
		return Table{}, s.refuse(ctx, a, object, "", ErrForbidden)
	}
	if err != nil {
		return Table{}, ErrInternal
	}
	if t.Columns == nil {
		t.Columns = []string{}
	}
	if t.Rows == nil {
		t.Rows = [][]string{}
	}
	if err := s.record(ctx, a, object, ActReport, "", OutcomeAllowed); err != nil {
		return Table{}, err
	}
	return t, nil
}

// SchemaKind is a kind as the window needs it.
type SchemaKind struct {
	Kind
	Write bool `json:"write"`
}

// SchemaView is a view's key and words.
type SchemaView struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
}

// Schema is the module as the actor sees it: the kinds they may read, with
// whether they may write each, and the views they may build.
type Schema struct {
	Module string       `json:"module"`
	Label  string       `json:"label"`
	Kinds  []SchemaKind `json:"kinds"`
	Views  []SchemaView `json:"views"`
}

// Schema is fixed words; only staff who may read some kind get it.
func (s *Service) Schema(ctx context.Context, a authz.Actor) (Schema, error) {
	out := Schema{Module: s.d.Spec.Module, Label: s.d.Spec.Label, Kinds: []SchemaKind{}, Views: []SchemaView{}}
	for _, k := range s.d.Spec.Kinds {
		if s.mayRead(a, k) {
			out.Kinds = append(out.Kinds, SchemaKind{Kind: k, Write: s.mayWrite(a, k)})
		}
	}
	if len(out.Kinds) == 0 {
		return Schema{}, s.refuse(ctx, a, s.d.Spec.Module+".schema", "", ErrForbidden)
	}
	for _, v := range s.d.Spec.Views {
		if s.mayView(a, v) {
			out.Views = append(out.Views, SchemaView{Key: v.Key, Label: v.Label, Hint: v.Hint})
		}
	}
	return out, nil
}

// owned reads a record of kind for the documents owner checks.
func (s *Service) owned(ctx context.Context, tenantID, kind, id string) (Kind, error) {
	k, ok := s.d.Spec.Kind(kind)
	if !ok || !ids.IsUUID(id) || !ids.IsUUID(tenantID) {
		return Kind{}, ErrNotFound
	}
	r, err := s.d.Store.Get(ctx, tenantID, id)
	if err != nil || r.Kind != kind {
		return Kind{}, ErrNotFound
	}
	return k, nil
}

// OwnerExists is the documents owner check that a record of kind exists
// in the business.
func (s *Service) OwnerExists(kind string) func(ctx context.Context, tenantID, id string) error {
	return func(ctx context.Context, tenantID, id string) error {
		_, err := s.owned(ctx, tenantID, kind, id)
		return err
	}
}

// OwnerMayRead is the documents owner check that the actor may read a
// record of kind.
func (s *Service) OwnerMayRead(kind string) func(ctx context.Context, a authz.Actor, id string) error {
	return func(ctx context.Context, a authz.Actor, id string) error {
		k, err := s.owned(ctx, a.TenantID, kind, id)
		if err != nil {
			return err
		}
		if !s.mayRead(a, k) {
			return ErrNotFound
		}
		return nil
	}
}

// OwnerMayWrite is the documents owner check that the actor may change a
// record of kind (attach a file to it).
func (s *Service) OwnerMayWrite(kind string) func(ctx context.Context, a authz.Actor, id string) error {
	return func(ctx context.Context, a authz.Actor, id string) error {
		k, err := s.owned(ctx, a.TenantID, kind, id)
		if err != nil {
			return err
		}
		if !s.mayRead(a, k) {
			return ErrNotFound
		}
		if !s.mayWrite(a, k) {
			return ErrForbidden
		}
		return nil
	}
}
