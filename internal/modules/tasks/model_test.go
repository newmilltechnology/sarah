package tasks

import (
	"testing"
	"time"
)

var synthNow = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

const (
	tID = "7e7e7e7e-0000-4000-8000-000000000001"
	iID = "7e7e7e7e-0000-4000-8000-000000000011"
	uID = "7e7e7e7e-0000-4000-8000-0000000000a1"
)

func item() Item {
	return Item{ID: iID, TenantID: tID, OwnerType: "property.unit", OwnerID: "unit-1", Category: "plumbing",
		Title: "SYNTH tap", Priority: Normal, Status: Open, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
}

func TestItemValidate(t *testing.T) {
	if err := item().Validate(); err != nil {
		t.Fatal(err)
	}
	at := synthNow
	cases := map[string]func(*Item){
		"owner_type":     func(i *Item) { i.OwnerType = "Property" },
		"owner_id":       func(i *Item) { i.OwnerID = "a b" },
		"category":       func(i *Item) { i.Category = "Plumbing" },
		"title":          func(i *Item) { i.Title = " " },
		"details":        func(i *Item) { i.Details = "a\x00b" },
		"priority":       func(i *Item) { i.Priority = "high" },
		"status":         func(i *Item) { i.Status, i.AssigneeUserID = Pending, uID },
		"assignee":       func(i *Item) { i.AssigneeUserID, i.AssigneeVendorID = uID, uID },
		"requester":      func(i *Item) { i.Requester = Requester{Kind: "guest", ID: "x"} },
		"decline_reason": func(i *Item) { i.DeclineReason = "SYNTH no" },
		"scheduled_for":  func(i *Item) { i.Status = Scheduled },
		"closed_at":      func(i *Item) { i.ClosedAt = &at },
		"synthetic":      func(i *Item) { i.Synthetic = false },
	}
	for field, change := range cases {
		it := item()
		change(&it)
		err := it.Validate()
		if got, ok := IsFieldError(err); !ok || got != field {
			t.Errorf("%s: got %v", field, err)
		}
	}
	em := item()
	em.Status, em.Emergency = Pending, true
	if got, _ := IsFieldError(em.Validate()); got != "status" {
		t.Error("a pending emergency is allowed")
	}
}

func TestTransitions(t *testing.T) {
	ok := [][2]Status{{Pending, Open}, {Pending, Declined}, {Pending, Cancelled}, {Open, Scheduled}, {Open, Done},
		{Scheduled, Open}, {Scheduled, InProgress}, {InProgress, Scheduled}, {InProgress, Done}}
	for _, m := range ok {
		if Transition(m[0], m[1]) != nil {
			t.Errorf("%s -> %s refused", m[0], m[1])
		}
	}
	bad := [][2]Status{{Pending, InProgress}, {Open, Pending}, {InProgress, Cancelled}, {Done, Open}, {Declined, Open}, {Cancelled, Open}}
	for _, m := range bad {
		if Transition(m[0], m[1]) == nil {
			t.Errorf("%s -> %s allowed", m[0], m[1])
		}
	}
}

func TestCommentAndVendorValidate(t *testing.T) {
	c := Comment{ID: iID, TenantID: tID, ItemID: iID, AuthorUserID: uID, Body: "SYNTH note", Synthetic: true, CreatedAt: synthNow}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	r := c
	r.AuthorUserID, r.AuthorRequester = "", Requester{Kind: RequesterCustomer, ID: "cust-1"}
	if got, _ := IsFieldError(r.Validate()); got != "shared" {
		t.Errorf("unshared requester comment: %v", r.Validate())
	}
	r.Shared = true
	if err := r.Validate(); err != nil {
		t.Error(err)
	}
	both := r
	both.AuthorUserID = uID
	if got, _ := IsFieldError(both.Validate()); got != "author" {
		t.Error("two authors allowed")
	}
	at := synthNow
	er := c
	er.ErasedAt = &at
	if got, _ := IsFieldError(er.Validate()); got != "body" {
		t.Error("erased comment keeps its body")
	}
	v := Vendor{ID: iID, TenantID: tID, Name: "SYNTH Co", Phone: "+12025550100", Email: "synth@example.invalid", Synthetic: true, CreatedAt: synthNow}
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
	v.Phone = "555"
	if got, _ := IsFieldError(v.Validate()); got != "phone" {
		t.Error("bad phone allowed")
	}
}
