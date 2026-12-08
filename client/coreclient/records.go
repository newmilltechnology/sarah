package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// The record modules' staff calls (/v1/<module>/..., internal/recordkit):
// one set of calls for every module built on the record kit. A server that
// does not carry the module answers 404. Records can name people: the
// window shows them and keeps them nowhere.

// RecordField is one field of a kind.
type RecordField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Min      int64    `json:"min,omitempty"`
	Max      int64    `json:"max,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	RefType  string   `json:"ref_type,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	List     bool     `json:"list,omitempty"`
}

// RecordKind is one kind of record, as the caller may use it.
type RecordKind struct {
	Name        string              `json:"name"`
	Label       string              `json:"label"`
	Plural      string              `json:"plural"`
	Parent      string              `json:"parent,omitempty"`
	Fields      []RecordField       `json:"fields"`
	Statuses    []string            `json:"statuses,omitempty"`
	Moves       map[string][]string `json:"moves,omitempty"`
	AppendOnly  bool                `json:"append_only,omitempty"`
	NewestFirst bool                `json:"newest_first,omitempty"`
	Write       bool                `json:"write"`
}

// RecordView is one of a module's reports.
type RecordView struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
}

// RecordSchema is a module as the caller sees it.
type RecordSchema struct {
	Module string       `json:"module"`
	Label  string       `json:"label"`
	Kinds  []RecordKind `json:"kinds"`
	Views  []RecordView `json:"views"`
}

// Kind returns the named kind.
func (s RecordSchema) Kind(name string) (RecordKind, bool) {
	for _, k := range s.Kinds {
		if k.Name == name {
			return k, true
		}
	}
	return RecordKind{}, false
}

// Record is one record.
type Record struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	ParentID  string            `json:"parent_id,omitempty"`
	RefType   string            `json:"ref_type,omitempty"`
	RefID     string            `json:"ref_id,omitempty"`
	Status    string            `json:"status"`
	Fields    map[string]string `json:"fields"`
	Version   int               `json:"version"`
	CreatedBy string            `json:"created_by"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// RecordDetail is one record and its children, by kind.
type RecordDetail struct {
	Record   Record              `json:"record"`
	Children map[string][]Record `json:"children"`
}

// RecordTable is a report.
type RecordTable struct {
	Title   string     `json:"title"`
	Note    string     `json:"note,omitempty"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	IDs     []string   `json:"ids,omitempty"`
}

// RecordQuery filters a list.
type RecordQuery struct {
	ParentID, RefID, Status, Search string
}

var (
	recordModuleRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
	recordKeyRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	recordIDRE     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// errRecordArg is a module, kind or id the window refuses before asking.
var errRecordArg = &APIError{Status: http.StatusBadRequest, Code: "invalid"}

func recordBase(module string) (string, error) {
	if !recordModuleRE.MatchString(module) {
		return "", errRecordArg
	}
	return "/v1/" + module, nil
}

// RecordSchema asks for a module's kinds and views.
func (c *Client) RecordSchema(ctx context.Context, module string) (RecordSchema, error) {
	base, err := recordBase(module)
	if err != nil {
		return RecordSchema{}, err
	}
	var out struct {
		Schema RecordSchema `json:"schema"`
	}
	err = c.call(ctx, http.MethodGet, base+"/schema", nil, nil, &out)
	return out.Schema, err
}

// Records lists a kind's records.
func (c *Client) Records(ctx context.Context, module, kind string, q RecordQuery) ([]Record, error) {
	base, err := recordBase(module)
	if err != nil || !recordModuleRE.MatchString(kind) {
		return nil, errRecordArg
	}
	v := url.Values{}
	for k, x := range map[string]string{"parent": q.ParentID, "ref": q.RefID, "status": q.Status, "q": q.Search} {
		if x != "" {
			v.Set(k, x)
		}
	}
	route := base + "/kinds/" + kind
	if len(v) > 0 {
		route += "?" + v.Encode()
	}
	var out struct {
		Records []Record `json:"records"`
	}
	err = c.call(ctx, http.MethodGet, route, nil, nil, &out)
	return out.Records, err
}

// CreateRecord saves a new record and returns it.
func (c *Client) CreateRecord(ctx context.Context, module, kind, parentID string, fields map[string]string) (Record, error) {
	base, err := recordBase(module)
	if err != nil || !recordModuleRE.MatchString(kind) || (parentID != "" && !recordIDRE.MatchString(parentID)) {
		return Record{}, errRecordArg
	}
	var out struct {
		Record Record `json:"record"`
	}
	err = c.call(ctx, http.MethodPost, base+"/kinds/"+kind, map[string]any{"parent_id": parentID, "fields": fields}, nil, &out)
	return out.Record, err
}

// GetRecord reads one record and its children.
func (c *Client) GetRecord(ctx context.Context, module, id string) (RecordDetail, error) {
	base, err := recordBase(module)
	if err != nil || !recordIDRE.MatchString(id) {
		return RecordDetail{}, errRecordArg
	}
	var out struct {
		Detail RecordDetail `json:"detail"`
	}
	err = c.call(ctx, http.MethodGet, base+"/records/"+id, nil, nil, &out)
	return out.Detail, err
}

// UpdateRecord replaces a record's fields at the version last read.
func (c *Client) UpdateRecord(ctx context.Context, module, id string, version int, fields map[string]string) (Record, error) {
	base, err := recordBase(module)
	if err != nil || !recordIDRE.MatchString(id) {
		return Record{}, errRecordArg
	}
	var out struct {
		Record Record `json:"record"`
	}
	err = c.call(ctx, http.MethodPut, base+"/records/"+id, map[string]any{"version": version, "fields": fields}, nil, &out)
	return out.Record, err
}

// MoveRecord changes a record's status at the version last read.
func (c *Client) MoveRecord(ctx context.Context, module, id string, version int, status string) (Record, error) {
	base, err := recordBase(module)
	if err != nil || !recordIDRE.MatchString(id) || !recordKeyRE.MatchString(status) {
		return Record{}, errRecordArg
	}
	var out struct {
		Record Record `json:"record"`
	}
	err = c.call(ctx, http.MethodPost, base+"/records/"+id+"/move", map[string]any{"version": version, "status": status}, nil, &out)
	return out.Record, err
}

// RecordReport builds one of a module's reports.
func (c *Client) RecordReport(ctx context.Context, module, key string) (RecordTable, error) {
	base, err := recordBase(module)
	if err != nil || !recordKeyRE.MatchString(key) {
		return RecordTable{}, errRecordArg
	}
	var out struct {
		Table RecordTable `json:"table"`
	}
	err = c.call(ctx, http.MethodGet, base+"/reports/"+key, nil, nil, &out)
	return out.Table, err
}
