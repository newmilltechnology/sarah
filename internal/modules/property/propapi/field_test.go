package propapi

import (
	"testing"

	"newmill-platform/internal/authz"
)

const synthVendorUser = "7e7e7e7e-0000-4000-8000-0000000000b1"

// A tech sees and moves only their own jobs; a vendor user sees the jobs of
// the vendor the administrator linked them to.
func TestFieldJobsOverHTTP(t *testing.T) {
	h := newHarness(t)
	tech := authz.Actor{TenantID: synthTenant, UserID: synthTech, Role: authz.RoleMaintenanceTech, MFAVerified: true}
	vend := authz.Actor{TenantID: synthTenant, UserID: synthVendorUser, Role: authz.RoleVendor, MFAVerified: true}
	h.store.AddStaff(synthTenant, synthTech)
	h.store.AddVendorUser(synthTenant, synthVendorUser)

	var p PropertyJSON
	h.do("POST", "/v1/property/properties", `{"name":"SYNTH Court","street":"1 Example Way","city":"Testville","kind":"residential"}`, &p)
	var u UnitJSON
	h.do("POST", "/v1/property/properties/"+p.ID+"/units", `{"label":"2B","status":"vacant"}`, &u)
	var v VendorJSON
	h.do("POST", "/v1/property/vendors", `{"name":"SYNTH Pipes Co","trade":"plumbing"}`, &v)
	open := func(summary string) RequestJSON {
		var q RequestJSON
		if c := h.do("POST", "/v1/property/requests", `{"unit_id":"`+u.ID+`","category":"plumbing","priority":"normal","summary":"`+summary+`"}`, &q); c != 201 {
			t.Fatalf("open %d", c)
		}
		return q
	}
	a, b := open("SYNTH drip"), open("SYNTH leak")
	if c := h.do("POST", "/v1/property/requests/"+a.ID+"/approve", `{"user_id":"`+synthTech+`"}`, nil); c != 200 {
		t.Fatalf("approve to tech %d", c)
	}
	if c := h.do("POST", "/v1/property/requests/"+b.ID+"/approve", `{"vendor_id":"`+v.ID+`"}`, nil); c != 200 {
		t.Fatalf("approve to vendor %d", c)
	}

	h.as = tech
	var jobs []JobJSON
	if c := h.do("GET", "/v1/property/jobs", "", &jobs); c != 200 || len(jobs) != 1 || jobs[0].ID != a.ID || jobs[0].UnitLabel != "2B" || jobs[0].Street != "1 Example Way" {
		t.Fatalf("tech jobs %d %+v", c, jobs)
	}
	if c := h.do("GET", "/v1/property/jobs/"+b.ID, "", nil); c != 404 {
		t.Errorf("tech read the vendor's job %d", c)
	}
	if c := h.do("GET", "/v1/property/requests", "", nil); c != 403 && c != 404 {
		t.Errorf("tech listed every request %d", c)
	}
	if c := h.do("GET", "/v1/property/residents", "", nil); c != 403 && c != 404 {
		t.Errorf("tech listed residents %d", c)
	}
	if c := h.do("POST", "/v1/property/jobs/"+a.ID+"/move", `{"to":"cancelled"}`, nil); c != 400 {
		t.Errorf("tech cancelled %d", c)
	}
	var j JobJSON
	if c := h.do("POST", "/v1/property/jobs/"+a.ID+"/move", `{"to":"in_progress"}`, &j); c != 200 || j.Status != "in_progress" {
		t.Fatalf("start %d %+v", c, j)
	}
	if c := h.do("POST", "/v1/property/vendors/"+v.ID+"/members", `{"user_id":"`+synthVendorUser+`"}`, nil); c != 403 {
		t.Errorf("tech linked a member %d", c)
	}

	h.as = vend
	if c := h.do("GET", "/v1/property/jobs", "", nil); c != 403 {
		t.Errorf("unlinked vendor user %d", c)
	}
	h.as = admin
	if c := h.do("POST", "/v1/property/vendors/"+v.ID+"/members", `{"user_id":"`+synthVendorUser+`"}`, nil); c != 204 {
		t.Fatalf("link member %d", c)
	}
	var members map[string][]string
	if c := h.do("GET", "/v1/property/vendors/"+v.ID+"/members", "", &members); c != 200 || len(members["user_ids"]) != 1 {
		t.Errorf("members %d %v", c, members)
	}
	h.as = vend
	if c := h.do("GET", "/v1/property/jobs", "", &jobs); c != 200 || len(jobs) != 1 || jobs[0].ID != b.ID || jobs[0].AssignedToUser {
		t.Fatalf("vendor jobs %d %+v", c, jobs)
	}
	if c := h.do("POST", "/v1/property/jobs/"+b.ID+"/move", `{"to":"done"}`, &j); c != 200 || j.Status != "done" {
		t.Fatalf("vendor done %d %+v", c, j)
	}
	h.as = admin
	if c := h.do("POST", "/v1/property/members/"+synthVendorUser+"/remove", `{}`, nil); c != 204 {
		t.Errorf("remove member %d", c)
	}
	h.as = vend
	if c := h.do("GET", "/v1/property/jobs", "", nil); c != 403 {
		t.Errorf("removed member %d", c)
	}
}
