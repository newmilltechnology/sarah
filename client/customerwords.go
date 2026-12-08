package main

import (
	"strings"

	"newmill-platform/client/coreclient"
)

// The build's words for its customers, which /v1/me carries; core, since
// the shared pages (live_pages.go) name customers in every build.

// customerWord is the build's word for its customers from /v1/me ("one" or
// "many"), or fallback when the server sends none.
func customerWord(me coreclient.Me, key, fallback string) string {
	if w := strings.TrimSpace(me.Words[key]); w != "" {
		return w
	}
	return fallback
}

// customersTitle is the plural as a heading or nav label: "Clients",
// "Members", "Pets".
func customersTitle(me coreclient.Me) string {
	w := customerWord(me, "many", "clients")
	return strings.ToUpper(w[:1]) + w[1:]
}

// customerOne is the singular in a sentence: "client", "member".
func customerOne(me coreclient.Me) string { return customerWord(me, "one", "client") }
