package propapi

import "testing"

// A lease that ends owing shows on the Arrears list until the
// administrator writes it off; the front desk can do neither.
func TestArrearsOverHTTP(t *testing.T) {
	h := newHarness(t)
	var p PropertyJSON
	h.do("POST", "/v1/property/properties", `{"name":"SYNTH Court","street":"1 Example Way","city":"Testville","kind":"residential"}`, &p)
	var u UnitJSON
	h.do("POST", "/v1/property/properties/"+p.ID+"/units", `{"label":"2B","status":"vacant"}`, &u)
	var res ResidentJSON
	if c := h.do("POST", "/v1/property/residents", `{"first_name":"SYNTH Ada","last_name":"Example"}`, &res); c != 201 {
		t.Fatalf("resident %d", c)
	}
	var l LeaseJSON
	if c := h.do("POST", "/v1/property/leases", `{"unit_id":"`+u.ID+`","resident_ids":["`+res.ID+`"],"start":"2026-09-15","rent_cents":150000,"deposit_cents":0}`, &l); c != 201 {
		t.Fatalf("lease %d", c)
	}
	h.do("POST", "/v1/property/leases/"+l.ID+"/activate", `{}`, nil)
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/charges", `{"kind":"fee","amount_cents":10000,"due_on":"2026-11-01"}`, nil); c != 201 {
		t.Fatalf("charge %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/end", `{"on":"2026-11-01"}`, nil); c != 200 {
		t.Fatalf("end %d", c)
	}
	var ar []ArrearsJSON
	if c := h.do("GET", "/v1/property/arrears", "", &ar); c != 200 || len(ar) != 1 || ar[0].Lease.ID != l.ID || ar[0].BalanceCents <= 0 {
		t.Fatalf("arrears %d %+v", c, ar)
	}
	h.as = desk
	if c := h.do("GET", "/v1/property/arrears", "", nil); c != 403 && c != 404 {
		t.Errorf("front desk arrears %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/write-off", `{"on":"2026-11-02"}`, nil); c != 403 {
		t.Errorf("front desk write off %d", c)
	}
	h.as = admin
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/write-off", `{"on":"not a date"}`, nil); c != 400 {
		t.Errorf("bad date %d", c)
	}
	var ch ChargeJSON
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/write-off", `{"on":"2026-11-02"}`, &ch); c != 201 || ch.Kind != "adjustment" || ch.AmountCents != -ar[0].BalanceCents {
		t.Fatalf("write off %d %+v", c, ch)
	}
	if c := h.do("GET", "/v1/property/arrears", "", &ar); c != 200 || len(ar) != 0 {
		t.Errorf("after write off %d %+v", c, ar)
	}
}
