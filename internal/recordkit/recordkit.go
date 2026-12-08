// Package recordkit is the shared engine of the industry record modules
// (suites build, 2026-12-07): a module describes its kinds of record, their
// fields, their statuses and its own rules in a Spec, and the kit gives it
// the service (permission on every read and write, an audit event for each,
// sealed fields, versions), the store (memory, and PostgreSQL in kitpg over
// the module's own table), the staff API (kithttp) and, in the window, the
// generic pages. Each module keeps its own table, in its own migration
// range, built from TableSQL; nothing is deleted.
//
// A record's fields are sealed together with the field key; only a date, an
// end date, a whole number and a reference to another module's record stay
// plain, for sorting, guards and reports. Names, notes and numbers that can
// identify a person are never plain.
package recordkit

import (
	"context"
	"errors"
	"regexp"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// CodeConflict is a stale version, a status move not allowed, or a module
// rule refusing a change (stock below zero, a double booking). HTTP 409.
const CodeConflict phiguard.Code = "conflict"

var (
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict  error = &phiguard.ClientError{Code: CodeConflict}
)

// FieldType is how a field is entered and checked.
type FieldType string

// The field types.
const (
	Text     FieldType = "text"     // one line, up to Max characters (default 200)
	LongText FieldType = "longtext" // several lines, up to Max (default 4000)
	Date     FieldType = "date"     // YYYY-MM-DD
	Int      FieldType = "int"      // a whole number from Min to Max
	Money    FieldType = "money"    // a decimal with up to two places, no currency named
	Choice   FieldType = "choice"   // one of Choices
	Bool     FieldType = "bool"     // "yes" or ""
	Ref      FieldType = "ref"      // a record of another module, by its documents owner type
)

// Field is one field of a kind.
type Field struct {
	Key      string    `json:"key"`
	Label    string    `json:"label"`
	Type     FieldType `json:"type"`
	Required bool      `json:"required,omitempty"`
	Min      int64     `json:"min,omitempty"`
	Max      int64     `json:"max,omitempty"`
	Choices  []string  `json:"choices,omitempty"`
	// RefType is the documents owner type a Ref field points at, such as
	// "customer".
	RefType string `json:"ref_type,omitempty"`
	Hint    string `json:"hint,omitempty"`
	// List shows the field as a column where the kind is listed.
	List bool `json:"list,omitempty"`
}

// Check is what a kind's rule sees when a record of it is created or
// changed: the record as it will be saved, the stored one before a change,
// and its siblings (the records in the kind's guard scope), read under the
// store's lock so no other change to that scope runs at the same time.
type Check struct {
	Actor    authz.Actor
	New      Record
	Old      *Record
	Siblings []Record
	// Parent is the record's parent as it stands under the guard's lock,
	// nil for a top-level kind.
	Parent *Record
	// Children, on a change to a record (Old set), is every record of each
	// child kind under it, read under the same locks the children's own
	// writes take: a rule can refuse a change its children forbid (a
	// container emptied while it still holds stock).
	Children []Record
	// Today is the business's date, YYYY-MM-DD.
	Today string
}

// Kind is one kind of record in a module.
type Kind struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Plural string `json:"plural"`
	// Parent is the kind, in the same module, every record of this kind
	// belongs to; "" for a top-level kind.
	Parent string  `json:"parent,omitempty"`
	Fields []Field `json:"fields"`
	// DayField, EndField and QtyField are the keys of the fields kept in
	// plain columns: a Date, a Date and an Int. "" for none.
	DayField string `json:"day_field,omitempty"`
	EndField string `json:"end_field,omitempty"`
	QtyField string `json:"qty_field,omitempty"`
	// Statuses are the kind's statuses, the first a new record's; none
	// means every record is "active".
	Statuses []string `json:"statuses,omitempty"`
	// Moves are the status changes allowed, from each status.
	Moves map[string][]string `json:"moves,omitempty"`
	// AppendOnly kinds are never edited once saved (a stock movement, a
	// drug log line); a mistake is answered by a new record, or by a
	// status move when Moves allows one.
	AppendOnly bool `json:"append_only,omitempty"`
	// Read and Write are who may read, and who may create, edit and move,
	// records of the kind; nil takes the Spec's.
	Read  func(authz.Role) bool `json:"-"`
	Write func(authz.Role) bool `json:"-"`
	// Rule is the kind's own check on a create, an edit or a status move;
	// an error refuses it (ErrConflict or ErrInvalid; anything else is
	// internal). nil for none.
	Rule func(ctx context.Context, c Check) error `json:"-"`
	// GuardAll widens the siblings a Rule sees from the record's parent
	// (or, for a top-level kind, every record of the kind) to every record
	// of the kind in the business.
	GuardAll bool `json:"-"`
	// NewestFirst lists records by date (or creation) newest first.
	NewestFirst bool `json:"newest_first,omitempty"`
	// Documents registers the kind with the documents module as an owner
	// type, "<module>.<kind>", so files and photos can be kept on its
	// records.
	Documents bool `json:"documents,omitempty"`
}

// Table is a view's answer: what the window shows as one table.
type Table struct {
	Title   string     `json:"title"`
	Note    string     `json:"note,omitempty"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	// IDs, when set, is the record each row is about, for a link.
	IDs []string `json:"ids,omitempty"`
}

// ViewInput is what a view's Build gets: the business's date and a loader
// of every record of a kind (records of a kind the actor may not read are
// refused).
type ViewInput struct {
	Today string
	Now   time.Time
	Load  func(kind string) ([]Record, error)
}

// View is a module's own report, such as parts below their reorder point.
type View struct {
	Key   string                                                 `json:"key"`
	Label string                                                 `json:"label"`
	Hint  string                                                 `json:"hint,omitempty"`
	Read  func(authz.Role) bool                                  `json:"-"`
	Build func(ctx context.Context, in ViewInput) (Table, error) `json:"-"`
}

// Spec is a module: its name (the audit source, the object prefix and the
// API path, /v1/<Module>), its kinds and its views.
type Spec struct {
	Module string
	Label  string
	Kinds  []Kind
	Views  []View
	// Read and Write are the module's default roles. Deny by default: a
	// role neither names is refused.
	Read  func(authz.Role) bool
	Write func(authz.Role) bool
}

// Roles returns a role check true for the roles listed.
func Roles(rs ...authz.Role) func(authz.Role) bool {
	return func(r authz.Role) bool {
		for _, x := range rs {
			if x == r {
				return true
			}
		}
		return false
	}
}

var (
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
	keyRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

// ErrSpec is a malformed Spec.
var ErrSpec = errors.New("recordkit: bad spec")

// Kind returns the named kind.
func (s Spec) Kind(name string) (Kind, bool) {
	for _, k := range s.Kinds {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

func (k Kind) field(key string) (Field, bool) {
	for _, f := range k.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// statuses is the kind's statuses, "active" when it names none.
func (k Kind) statuses() []string {
	if len(k.Statuses) == 0 {
		return []string{"active"}
	}
	return k.Statuses
}

// Validate checks a Spec: well-formed names and keys, each field typed and
// bounded, at most one Ref field per kind, plain-column fields of the right
// type, parents that exist and come first, moves between real statuses, and
// roles for the module.
func (s Spec) Validate() error {
	if !nameRE.MatchString(s.Module) || s.Label == "" || len(s.Kinds) == 0 || s.Read == nil || s.Write == nil {
		return ErrSpec
	}
	seen := map[string]bool{}
	for _, k := range s.Kinds {
		if !nameRE.MatchString(k.Name) || seen[k.Name] || k.Label == "" || k.Plural == "" || len(k.Fields) == 0 {
			return ErrSpec
		}
		if k.Parent != "" && !seen[k.Parent] {
			return ErrSpec
		}
		seen[k.Name] = true
		keys, refs := map[string]bool{}, 0
		for _, f := range k.Fields {
			if !keyRE.MatchString(f.Key) || keys[f.Key] || f.Label == "" {
				return ErrSpec
			}
			keys[f.Key] = true
			switch f.Type {
			case Text, LongText, Date, Money, Bool:
			case Int:
				if f.Max <= f.Min {
					return ErrSpec
				}
			case Choice:
				if len(f.Choices) == 0 {
					return ErrSpec
				}
			case Ref:
				refs++
				if f.RefType == "" || len(f.RefType) > 64 {
					return ErrSpec
				}
			default:
				return ErrSpec
			}
		}
		if refs > 1 {
			return ErrSpec
		}
		for key, want := range map[string]FieldType{k.DayField: Date, k.EndField: Date, k.QtyField: Int} {
			if key == "" {
				continue
			}
			if f, ok := k.field(key); !ok || f.Type != want {
				return ErrSpec
			}
		}
		if k.EndField != "" && k.DayField == "" {
			return ErrSpec
		}
		st := map[string]bool{}
		for _, x := range k.statuses() {
			if !keyRE.MatchString(x) || st[x] {
				return ErrSpec
			}
			st[x] = true
		}
		for from, tos := range k.Moves {
			if !st[from] {
				return ErrSpec
			}
			for _, to := range tos {
				if !st[to] || to == from {
					return ErrSpec
				}
			}
		}
	}
	vs := map[string]bool{}
	for _, v := range s.Views {
		if !keyRE.MatchString(v.Key) || vs[v.Key] || v.Label == "" || v.Build == nil {
			return ErrSpec
		}
		vs[v.Key] = true
	}
	return nil
}

// Record is one record, as the API gives it.
type Record struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	ParentID string            `json:"parent_id,omitempty"`
	RefType  string            `json:"ref_type,omitempty"`
	RefID    string            `json:"ref_id,omitempty"`
	Status   string            `json:"status"`
	Fields   map[string]string `json:"fields"`
	Version  int               `json:"version"`
	// CreatedBy is the staff member who saved it first.
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Row is a record as stored: the fields kept plain, the rest sealed.
type Row struct {
	ID, TenantID, Kind, ParentID string
	RefType, RefID               string
	Status                       string
	Day, DayEnd                  string // YYYY-MM-DD, "" for none
	Qty                          int64
	Sealed                       []byte
	Version                      int
	CreatedBy                    string
	CreatedAt, UpdatedAt         time.Time
}

// RefCell is a view's cell that names another record: the window shows
// the record's name in its place (a customer's display name, or a record
// module's record by its listed fields), so views carry no names of
// records outside their own module.
func RefCell(refType, id string) string { return "@ref:" + refType + ":" + id }
