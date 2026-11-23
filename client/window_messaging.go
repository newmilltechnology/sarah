package main

import "net/http"

// The secure messaging module's part of the window: the staff inbox, a
// conversation and its reply form (live_messaging.go). It shows in the
// builds that carry customers the staff may write to; the property build
// joins when its residents use the neutral customers module.
func init() {
	registerWindow(windowModule{
		Name: "messaging", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "messages", Label: "Messages", Href: "/messages"}},
		Match: prefixMatch("/messages"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.messagingRoutes(w, r) },
	})
}
