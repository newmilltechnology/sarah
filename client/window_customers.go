//go:build !assembly || m_customers

package main

import (
	"net/http"
	"strings"
)

// The customers module's part of the window: the home page, the customer
// list, a new customer and a customer's own pages.
//
// It registers from a package-level variable rather than init so that it is
// still the first module in the registry, ahead of every init in the other
// window files: the nav keeps its order (Clients first) and the home page
// is still this module's.
var _ = registerCustomersWindow()

func registerCustomersWindow() bool {
	registerWindow(windowModule{
		Name: "customers", Home: true, Show: notPropertyBuild,
		Nav:   []navLink{{Key: "clients", Label: "Clients", LabelFor: customersTitle, Href: "/"}},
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
	return true
}
