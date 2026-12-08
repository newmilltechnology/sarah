//go:build !assembly || m_swim

package main

import (
	"net/http"

	"newmill-platform/client/coreclient"
)

// The swim lessons module's part of the window: swimmers by level, a
// swimmer's card with skill marks and the move up, and the owner's levels
// and skills (live_swim.go). Only a build carrying swim shows the link;
// the staff roles that mark skills are the server's, mirrored here only to
// hide it.
func init() {
	registerWindow(windowModule{
		Name: "swim", Show: swimRole,
		Nav:   []navLink{{Key: "swim", Label: "Swimmers", Href: "/swim"}},
		Match: prefixMatch("/swim"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.swimRoutes(w, r) },
	})
}

// swimRole is whether me works with swimmers: the owner, instructors and
// the front desk (the swim service's staff roles), in the
// swim school build or the development build that carries every module.
func swimRole(me coreclient.Me) bool {
	if me.Build != "swimschool" && me.Build != "clinic" && me.Build != "" {
		return false
	}
	return me.Role == "admin" || me.Role == "instructor" || me.Role == "front_desk"
}
