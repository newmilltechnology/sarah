//go:build !assembly || m_videovisits

package main

import (
	"net/http"
	"strings"
)

// The video visits module's part of the window: the clinician's visit
// pages under /visit/, whose posts (signaling) take a larger body.
func init() {
	registerWindow(windowModule{
		Name:       "videovisits",
		Match:      func(path string) bool { return strings.HasPrefix(path, "/visit/") },
		Serve:      func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.visitRoutes(w, r) },
		Background: visitPollPath,
		BodyLimit: func(path string) int64 {
			if strings.HasPrefix(path, "/visit/") {
				return 160 << 10
			}
			return 0
		},
	})
}
