package propapi

import "testing"

// The deposit statement over HTTP: the desk itemizes, only the
// administrator settles and records the refund.
func TestDepositOverHTTP(t *testing.T) {
	h := newHarness(t)
	var p PropertyJSON
	h.do("POST", "/v1/property/properties", `{"name":"SYNTH Court","street":"1 Example Way","city":"Testville","kind":"residential"}`, &p)
	var u UnitJSON
	h.do("POST", "/v1/property/properties/"+p.ID+"/units", `{"label":"2B","status":"vacant"}`, &u)
	var res ResidentJSON
	h.do("POST", "/v1/property/residents", `{"first_name":"SYNTH Ada","last_name":"Example"}`, &res)
	var l LeaseJSON
	if c := h.do("POST", "/v1/property/leases", `{"unit_id":"`+u.ID+`","resident_ids":["`+res.ID+`"],"start":"2026-09-15","rent_cents":150000,"deposit_cents":150000}`, &l); c != 201 {
		t.Fatalf("lease %d", c)
	}
	h.do("POST", "/v1/property/leases/"+l.ID+"/activate", `{}`, nil)
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/charges", `{"kind":"deposit","amount_cents":150000,"due_on":"2026-09-15"}`, nil); c != 201 {
		t.Fatalf("deposit charge %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/payments", `{"amount_cents":150000,"method":"check"}`, nil); c != 201 {
		t.Fatalf("payment %d", c)
	}
	h.as = desk
	var it DepositItemJSON
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/items", `{"description":"SYNTH carpet cleaning","amount_cents":12500}`, &it); c != 201 || it.ID == "" {
		t.Fatalf("item %d %+v", c, it)
	}
	var wrong DepositItemJSON
	h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/items", `{"description":"SYNTH wrong","amount_cents":100}`, &wrong)
	if c := h.do("POST", "/v1/property/deposit-items/"+wrong.ID+"/void", `{}`, nil); c != 204 {
		t.Errorf("void %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/items", `{"description":"","amount_cents":100}`, nil); c != 400 {
		t.Errorf("empty item %d", c)
	}
	h.do("POST", "/v1/property/leases/"+l.ID+"/end", `{"on":"2026-11-30"}`, nil)
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/settle", `{"on":"2026-12-05"}`, nil); c != 403 {
		t.Errorf("desk settled %d", c)
	}
	h.as = admin
	var d DepositJSON
	if c := h.do("GET", "/v1/property/leases/"+l.ID+"/deposit", "", &d); c != 200 || d.HeldCents != 150000 || d.DeductionsCents != 12500 || d.ResultCents != 137500 || len(d.Items) != 2 || d.SettledOn != "" {
		t.Fatalf("draft %d %+v", c, d)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/settle", `{"on":"later"}`, nil); c != 400 {
		t.Errorf("bad date %d", c)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/settle", `{"on":"2026-12-05"}`, &d); c != 200 || d.SettledOn != "2026-12-05" || d.BalanceCents != -137500 {
		t.Fatalf("settle %d %+v", c, d)
	}
	var ch ChargeJSON
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/refund", `{"on":"2026-12-06"}`, &ch); c != 201 || ch.AmountCents != 137500 {
		t.Fatalf("refund %d %+v", c, ch)
	}
	if c := h.do("POST", "/v1/property/leases/"+l.ID+"/deposit/items", `{"description":"SYNTH late","amount_cents":100}`, nil); c != 400 {
		t.Errorf("item after settling %d", c)
	}
}
