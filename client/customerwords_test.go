package main

import (
	"testing"

	"newmill-platform/client/coreclient"
)

// The window names customers in the build's words, and "clients" when the
// server sends none.
func TestCustomerWords(t *testing.T) {
	members := coreclient.Me{Words: map[string]string{"one": "member", "many": "members"}}
	if customersTitle(members) != "Members" || customerOne(members) != "member" {
		t.Fatalf("members: %q, %q", customersTitle(members), customerOne(members))
	}
	if none := (coreclient.Me{}); customersTitle(none) != "Clients" || customerOne(none) != "client" {
		t.Fatalf("no words: %q, %q", customersTitle(none), customerOne(none))
	}
}
