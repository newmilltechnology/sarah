package main

import (
	"net/http"
	"strings"
)

// The window parts of the modules this build carries. Each moves into its
// module's own build-tagged file when the builds are split (plan v2 step 7).
func init() {
	registerWindow(windowModule{
		Name: "clientrecord", Home: true, Show: notPropertyBuild,
		Nav:   []navLink{{Key: "clients", Label: "Clients", Href: "/"}},
		Match: prefixMatch("/clients"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) {
			switch path := r.URL.Path; {
			case path == "/":
				h.clientsPage(w, r)
			case path == "/clients/new":
				h.newClient(w, r)
			case strings.HasPrefix(path, "/clients/"):
				h.clientRoutes(w, r, strings.TrimPrefix(path, "/clients/"))
			default:
				writePlain(w, http.StatusNotFound, "not found\n")
			}
		},
	})
	registerWindow(windowModule{
		Name: "scheduling", Show: notPropertyBuild,
		Nav: []navLink{{Key: "schedule", Label: "Schedule", Href: "/schedule"}},
		Match: func(path string) bool {
			return path == "/schedule" || strings.HasPrefix(path, "/appointments/")
		},
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) {
			switch path := r.URL.Path; {
			case path == "/schedule":
				h.schedulePage(w, r)
			case strings.HasPrefix(path, "/appointments/") && r.Method == http.MethodPost:
				h.appointmentAction(w, r, strings.TrimPrefix(path, "/appointments/"))
			default:
				writePlain(w, http.StatusNotFound, "not found\n")
			}
		},
	})
	registerWindow(windowModule{
		Name: "estimates", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "estimates", Label: "Estimates", Href: "/estimates"}},
		Match: prefixMatch("/estimates"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.estimatesRoutes(w, r) },
	})
	registerWindow(windowModule{
		Name: "portal", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "portal", Label: "Portal", Href: "/portal"}},
		Match: prefixMatch("/portal"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.portalRoutes(w, r) },
	})
	registerWindow(windowModule{
		Name:  "property",
		Nav:   []navLink{{Key: "property", Label: "Property", Href: "/property"}},
		Match: prefixMatch("/property"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.propertyRoutes(w, r) },
	})
	registerWindow(windowModule{
		Name:  "videovisits",
		Match: func(path string) bool { return strings.HasPrefix(path, "/visit/") },
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.visitRoutes(w, r) },
	})
}
