package kithttp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/recordkit"
)

func id(t *testing.T) string {
	t.Helper()
	v, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func spec() recordkit.Spec {
	office := recordkit.Roles(authz.RoleAdmin)
	return recordkit.Spec{Module: "synthkit", Label: "SYNTH", Read: office, Write: office,
		Kinds: []recordkit.Kind{{Name: "thing", Label: "Thing", Plural: "Things", Statuses: []string{"open", "closed"},
			Moves:  map[string][]string{"open": {"closed"}},
			Fields: []recordkit.Field{{Key: "name", Label: "Name", Type: recordkit.Text, Required: true}}}},
		Views: []recordkit.View{{Key: "count", Label: "Count", Build: func(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
			l, err := in.Load("thing")
			return recordkit.Table{Title: "Count", Columns: []string{"n"}, Rows: [][]string{{strings.Repeat("x", len(l))}}}, err
		}}}}
}

func TestRoutes(t *testing.T) {
	svc, err := recordkit.New(recordkit.Deps{Spec: spec(), Store: recordkit.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{3}, 32), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	admin := authz.Actor{TenantID: id(t), UserID: id(t), Role: authz.RoleAdmin, MFAVerified: true}
	vendor := admin
	vendor.Role = authz.RoleVendor
	as := admin
	mux := http.NewServeMux()
	for _, r := range Routes(svc) {
		h := r.Handler
		mux.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, as) })
	}
	call := func(method, path, body string) (int, map[string]json.RawMessage) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(w, req)
		out := map[string]json.RawMessage{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if c, _ := call("GET", "/v1/synthkit/schema", ""); c != 200 {
		t.Fatalf("schema %d", c)
	}
	c, out := call("POST", "/v1/synthkit/kinds/thing", `{"fields":{"name":"SYNTH one"}}`)
	if c != 201 {
		t.Fatalf("create %d", c)
	}
	var rec recordkit.Record
	_ = json.Unmarshal(out["record"], &rec)
	if c, _ := call("POST", "/v1/synthkit/kinds/thing", `{"fields":{}}`); c != 400 {
		t.Fatalf("invalid create %d", c)
	}
	if c, _ := call("GET", "/v1/synthkit/kinds/thing?q=one", ""); c != 200 {
		t.Fatalf("list %d", c)
	}
	if c, _ := call("GET", "/v1/synthkit/records/"+rec.ID, ""); c != 200 {
		t.Fatalf("get %d", c)
	}
	if c, _ := call("GET", "/v1/synthkit/records/nope", ""); c != 404 {
		t.Fatalf("bad id %d", c)
	}
	if c, _ := call("PUT", "/v1/synthkit/records/"+rec.ID, `{"version":1,"fields":{"name":"SYNTH two"}}`); c != 200 {
		t.Fatalf("update %d", c)
	}
	if c, _ := call("POST", "/v1/synthkit/records/"+rec.ID+"/move", `{"version":1,"status":"closed"}`); c != 409 {
		t.Fatalf("stale move %d", c)
	}
	if c, _ := call("POST", "/v1/synthkit/records/"+rec.ID+"/move", `{"version":2,"status":"closed"}`); c != 200 {
		t.Fatalf("move %d", c)
	}
	if c, _ := call("GET", "/v1/synthkit/reports/count", ""); c != 200 {
		t.Fatalf("report %d", c)
	}
	as = vendor
	if c, _ := call("GET", "/v1/synthkit/kinds/thing", ""); c != 403 {
		t.Fatalf("vendor list %d", c)
	}
	if c, _ := call("GET", "/v1/synthkit/records/"+rec.ID, ""); c != 404 {
		t.Fatalf("vendor get %d", c)
	}
}
