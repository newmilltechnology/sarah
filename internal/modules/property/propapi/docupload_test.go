package propapi

import (
	"strconv"
	"strings"
	"testing"
)

// Starting a scanned document over HTTP: the administrator only; the reply
// names where its file goes; it stays out of the list until the file comes.
func TestDocumentStartOverHTTP(t *testing.T) {
	h := newHarness(t)
	var p PropertyJSON
	h.do("POST", "/v1/property/properties", `{"name":"SYNTH Court","street":"1 Example Way","city":"Testville","kind":"residential"}`, &p)
	var u UnitJSON
	h.do("POST", "/v1/property/properties/"+p.ID+"/units", `{"label":"2B","status":"vacant"}`, &u)
	var res ResidentJSON
	h.do("POST", "/v1/property/residents", `{"first_name":"SYNTH Ada","last_name":"Example"}`, &res)
	var l LeaseJSON
	if c := h.do("POST", "/v1/property/leases", `{"unit_id":"`+u.ID+`","resident_ids":["`+res.ID+`"],"start":"2026-09-15","rent_cents":150000}`, &l); c != 201 {
		t.Fatalf("lease %d", c)
	}
	body := func(size int64, ct string) string {
		return `{"owner_type":"lease","owner_id":"` + l.ID + `","title":"SYNTH signed lease","kind":"lease","content_type":"` + ct +
			`","size":` + strconv.FormatInt(size, 10) + `,"sha256":"` + strings.Repeat("ab", 32) + `"}`
	}
	h.as = desk
	if c := h.do("POST", "/v1/property/documents/uploads", body(20<<20, "application/pdf"), nil); c != 403 {
		t.Errorf("desk started %d", c)
	}
	h.as = admin
	if c := h.do("POST", "/v1/property/documents/uploads", body(20<<20, "text/plain"), nil); c != 400 {
		t.Errorf("text %d", c)
	}
	if c := h.do("POST", "/v1/property/documents/uploads", body(51<<20, "application/pdf"), nil); c != 400 {
		t.Errorf("too large %d", c)
	}
	var d DocumentUploadJSON
	if c := h.do("POST", "/v1/property/documents/uploads", body(20<<20, "application/pdf"), &d); c != 201 || d.Ref != d.ID ||
		d.UploadModule != "property" || d.UploadKind != "document" || d.Size != 20<<20 || d.UploadID != "" {
		t.Fatalf("start %d %+v", c, d)
	}
	var list []DocumentJSON
	if c := h.do("GET", "/v1/property/documents?owner_type=lease&owner_id="+l.ID, "", &list); c != 200 || len(list) != 0 {
		t.Errorf("pending listed %d %+v", c, list)
	}
	if c := h.do("GET", "/v1/property/documents/"+d.ID, "", nil); c != 404 {
		t.Errorf("pending read %d", c)
	}
}
