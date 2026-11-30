//go:build !assembly || m_property

package main

import (
	"net/http"
	"strings"
)

// The property module's part of the window: its pages under /property,
// and the administrator's scanned lease pages, which take a larger body.
func init() {
	registerWindow(windowModule{
		Name:  "property",
		Nav:   []navLink{{Key: "property", Label: "Property", Href: "/property"}},
		Match: prefixMatch("/property"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.propertyRoutes(w, r) },
		BodyLimit: func(path string) int64 {
			if strings.HasPrefix(path, "/property/leases/") && strings.HasSuffix(path, "/documents") {
				return docsFormLimit // the administrator's scanned pages
			}
			return 0
		},
	})
}
